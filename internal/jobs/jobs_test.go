package jobs

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/config"
	"github.com/PeterKelemen2/VortexDL/internal/egress"
	"github.com/PeterKelemen2/VortexDL/internal/events"
	"github.com/PeterKelemen2/VortexDL/internal/library"
	"github.com/PeterKelemen2/VortexDL/internal/store"
	"github.com/PeterKelemen2/VortexDL/internal/ytdlp"
	"github.com/PeterKelemen2/VortexDL/internal/ytdlp/ytdlptest"
)

type env struct {
	t      *testing.T
	st     *store.Store
	hub    *events.Hub
	svc    *Service
	cfg    config.Downloads
	userID int64
	fake   string
}

func newEnv(t *testing.T, mod func(*config.Downloads)) *env {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, st: st, hub: events.NewHub(), fake: ytdlptest.Binary(t)}
	e.userID = e.addUser("alice")
	e.cfg = config.Downloads{
		DeviceDir: filepath.Join(dir, "device"), Retention: 24 * time.Hour, Quota: 1 << 30,
		MaxFileSize: 1 << 30, Workers: 2, PlaylistMaxItems: 10, CacheDir: filepath.Join(dir, "cache"),
		YtdlpPath: e.fake, FilenameMode: config.FilenameDefault, AllowCreateFolders: true, BrowseMaxEntries: 100,
		Destinations: []config.Destination{{Name: "Videos", Path: filepath.Join(dir, "videos")}},
	}
	if err := os.MkdirAll(e.cfg.Destinations[0].Path, 0o755); err != nil {
		t.Fatal(err)
	}
	if mod != nil {
		mod(&e.cfg)
	}
	e.svc = e.newService()
	return e
}

func (e *env) addUser(name string) int64 {
	now := store.NewTime(time.Now())
	res, err := e.st.W.Exec(`INSERT INTO users (username, hashed_password, role_id, created_at, updated_at)
		VALUES (?, 'x', (SELECT id FROM roles WHERE name='user'), ?, ?)`, name, now, now)
	if err != nil {
		e.t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func (e *env) newService() *Service {
	proxy, err := egress.New(false, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { proxy.Close() })
	lib := library.New(e.cfg.Destinations, e.cfg.BrowseMaxEntries, false)
	if err := lib.Check(); err != nil {
		e.t.Fatal(err)
	}
	return New(e.st, e.cfg, e.hub, &ytdlp.StaticLocator{Path: e.cfg.YtdlpPath}, proxy, lib, slog.New(slog.DiscardHandler))
}

func (e *env) start() {
	e.t.Helper()
	if err := e.svc.Start(context.Background()); err != nil {
		e.t.Fatal(err)
	}
	svc := e.svc
	e.t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = svc.Stop(ctx)
	})
}

func (e *env) create(url string, opts ytdlp.Options) View {
	e.t.Helper()
	v, err := e.svc.Create(context.Background(), Requester{UserID: e.userID}, CreateRequest{URL: url, Options: opts})
	if err != nil {
		e.t.Fatal(err)
	}
	return v
}

// wait polls the job until cond holds.
func (e *env) wait(id int64, cond func(View) bool) View {
	e.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		v, err := e.svc.Get(context.Background(), e.userID, id)
		if err != nil {
			e.t.Fatal(err)
		}
		if cond(v) {
			return v
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("job %d: condition not met; last state %+v", id, v)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func terminal(v View) bool {
	return v.Status == "finished" || v.Status == "failed" || v.Status == "canceled"
}

func (e *env) waitIdle(id int64) {
	e.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for e.svc.isActive(id) {
		if time.Now().After(deadline) {
			e.t.Fatalf("job %d still active", id)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func readAll(t *testing.T, f File) string {
	t.Helper()
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestDownloadToDevice(t *testing.T) {
	e := newEnv(t, nil)
	sub := e.hub.Subscribe(e.userID, false)
	e.start()

	before := time.Now()
	v := e.create("https://media.example/ok", ytdlp.Options{})
	if v.Status != "queued" || v.Stage != "queued" || v.Options.Quality != "best" || v.Destination != "device" {
		t.Fatalf("created: %+v", v)
	}
	v = e.wait(v.ID, terminal)
	if v.Status != "finished" || v.Stage != "done" || v.Progress.Percent != 100 {
		t.Fatalf("finished: %+v error=%+v", v, v.Error)
	}
	if *v.Title != "Fake Video" || *v.Uploader != "Tester" || *v.DurationSeconds != 12.5 ||
		*v.SourceURL != "https://media.example/watch/abc" || *v.YtdlpVersion != ytdlptest.Version {
		t.Fatalf("metadata: %+v", v)
	}
	if len(v.Files) != 1 || v.Files[0].Name != "Fake Video.mp4" || v.Files[0].SizeBytes != 22 ||
		*v.Files[0].MediaType != "video/mp4" || !v.Files[0].Available || v.Files[0].RelativePath != nil {
		t.Fatalf("files: %+v", v.Files)
	}
	if v.FilesExpireAt == nil || v.FilesExpireAt.Before(before.Add(24*time.Hour-time.Minute)) {
		t.Fatalf("expiry: %v", v.FilesExpireAt)
	}
	f, err := e.svc.OpenFile(context.Background(), Requester{UserID: e.userID}, v.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := readAll(t, f); got != "video-bytes-0123456789" {
		t.Fatalf("content %q", got)
	}
	if _, err := os.Stat(e.svc.stagingDir(v.ID)); !os.IsNotExist(err) {
		t.Fatal("staging folder left behind")
	}
	if _, err := os.Stat(e.svc.stagingDir(v.ID) + ".jsonl"); !os.IsNotExist(err) {
		t.Fatal("metadata file left behind")
	}
	// The thumbnail gave the palette and was deleted; it isn't a job file.
	if !slices.Equal(v.Palette, ytdlptest.ThumbnailA) {
		t.Fatalf("palette: %v", v.Palette)
	}
	if _, err := os.Stat(e.svc.thumbnailDir(v.ID)); !os.IsNotExist(err) {
		t.Fatal("thumbnail folder left behind")
	}
	if _, err := e.svc.OpenFile(context.Background(), Requester{UserID: e.addUser("mallory")}, v.ID, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another user opened the file: %v", err)
	}

	// Events: queued, running, a progress update, finished.
	var frames []string
	for len(sub.C) > 0 {
		frames = append(frames, string(<-sub.C))
	}
	all := strings.Join(frames, "")
	for _, want := range []string{`"status":"queued"`, `"status":"running"`, `"percent":50`, `"stage":"postprocessing"`, `"status":"finished"`} {
		if !strings.Contains(all, want) {
			t.Errorf("no event with %s in %d frames", want, len(frames))
		}
	}
	if !strings.HasPrefix(frames[0], "event: job_update\ndata: {") {
		t.Fatalf("frame format: %q", frames[0])
	}
	if !strings.Contains(frames[0], `"palette":[]`) {
		t.Fatalf("queued job without an empty palette: %q", frames[0])
	}
	// The palette goes out while the job is still running.
	if !slices.ContainsFunc(frames, func(f string) bool {
		return strings.Contains(f, `"status":"running"`) && strings.Contains(f, `"palette":["#c83c28","#2850b4"]`)
	}) {
		t.Errorf("no running job_update with the palette in %d frames", len(frames))
	}
}

func TestPaletteDuringDownload(t *testing.T) {
	e := newEnv(t, nil)
	e.start()
	release := filepath.Join(t.TempDir(), "release")
	v := e.create("https://media.example/wait?file="+release, ytdlp.Options{EmbedThumbnail: true})
	got := e.wait(v.ID, func(v View) bool { return len(v.Palette) > 0 })
	if got.Status != "running" || !slices.Equal(got.Palette, ytdlptest.ThumbnailA) {
		t.Fatalf("while downloading: %s %v", got.Status, got.Palette)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	v = e.wait(v.ID, terminal)
	if v.Status != "finished" || !slices.Equal(v.Palette, ytdlptest.ThumbnailA) || len(v.Files) != 1 || v.Files[0].Name != "Waited.mp4" {
		t.Fatalf("finished: %s %v %+v", v.Status, v.Palette, v.Files)
	}
	// Stored, not only sent.
	j, err := store.GetJob(context.Background(), e.st.R, v.ID)
	if err != nil || j.Palette.String != `["#c83c28","#2850b4"]` || !j.HasThumbnail {
		t.Fatalf("stored palette %q, thumbnail %v, %v", j.Palette.String, j.HasThumbnail, err)
	}
	if !v.HasThumbnail {
		t.Fatal("finished job without has_thumbnail")
	}
	b, err := e.svc.Thumbnail(context.Background(), e.userID, v.ID)
	if err != nil || !bytes.HasPrefix(b, []byte{0xFF, 0xD8, 0xFF}) {
		t.Fatalf("thumbnail: %d bytes, %v", len(b), err)
	}
	if _, err := e.svc.Thumbnail(context.Background(), e.addUser("mallory"), v.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another user read the thumbnail: %v", err)
	}
}

func TestBadThumbnailLeavesPaletteEmpty(t *testing.T) {
	e := newEnv(t, nil)
	e.start()
	v := e.wait(e.create("https://media.example/badthumb", ytdlp.Options{}).ID, terminal)
	if v.Status != "finished" || len(v.Files) != 1 || v.Files[0].Name != "Fake Video.mp4" {
		t.Fatalf("job: %s %+v %+v", v.Status, v.Error, v.Files)
	}
	if v.Palette == nil || len(v.Palette) != 0 || v.HasThumbnail {
		t.Fatalf("palette: %#v, thumbnail %v, want neither", v.Palette, v.HasThumbnail)
	}
	if _, err := e.svc.Thumbnail(context.Background(), e.userID, v.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("thumbnail of a job without one: %v", err)
	}
	e.waitIdle(v.ID)
	if _, err := os.Stat(e.svc.thumbnailDir(v.ID)); !os.IsNotExist(err) {
		t.Fatal("thumbnail folder left behind")
	}
}

func TestDecodePalette(t *testing.T) {
	for _, tc := range []struct {
		stored string
		valid  bool
		want   []string
	}{
		{`["#c83c28","#2850b4"]`, true, []string{"#c83c28", "#2850b4"}},
		{``, false, []string{}},
		{`[]`, true, []string{}},
		{`not json`, true, []string{}},
		{`["#C83C28"]`, true, []string{}},
		{`["red"]`, true, []string{}},
		{`["#000000","#111111","#222222","#333333","#444444"]`, true, []string{}},
	} {
		got := decodePalette(sql.NullString{String: tc.stored, Valid: tc.valid})
		if got == nil || !slices.Equal(got, tc.want) {
			t.Errorf("decodePalette(%q) = %#v, want %#v", tc.stored, got, tc.want)
		}
	}
}

func TestCleanStagingRemovesThumbnails(t *testing.T) {
	e := newEnv(t, nil)
	left := filepath.Join(e.svc.stagingRoot(), "77.thumb")
	if err := os.MkdirAll(left, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(left, "00001.webp"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.start()
	if _, err := os.Stat(left); !os.IsNotExist(err) {
		t.Fatal("a crashed job's thumbnail folder survived the start")
	}
}

func TestPlaylistAndArchive(t *testing.T) {
	e := newEnv(t, nil)
	e.start()
	v := e.wait(e.create("https://media.example/playlist", ytdlp.Options{AllowPlaylist: true, Quality: "audio_only"}).ID, terminal)
	if v.Status != "finished" || len(v.Files) != 3 || *v.Title != "Fake List" || v.DurationSeconds != nil {
		t.Fatalf("playlist: %+v %+v", v, v.Files)
	}
	if v.Warnings == nil || len(v.Warnings) != 0 {
		t.Fatalf("warnings must be an empty list: %#v", v.Warnings)
	}
	// One palette per job: the first entry's.
	if !slices.Equal(v.Palette, ytdlptest.ThumbnailA) {
		t.Fatalf("palette: %v", v.Palette)
	}
	for i, f := range v.Files {
		if f.Index != i || f.Name != "00"+strconv.Itoa(i+1)+" - Track "+strconv.Itoa(i+1)+".mp3" || *f.MediaType != "audio/mpeg" {
			t.Fatalf("file %d: %+v", i, f)
		}
	}
	name, write, err := e.svc.Archive(context.Background(), Requester{UserID: e.userID}, v.ID)
	if err != nil || name != "Fake List.zip" {
		t.Fatalf("Archive: %q %v", name, err)
	}
	var buf bytes.Buffer
	if err := write(&buf); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	if len(zr.File) != 3 || zr.File[1].Name != "002 - Track 2.mp3" || zr.File[1].Method != zip.Store {
		t.Fatalf("zip entries: %+v", zr.File)
	}
	rc, _ := zr.File[2].Open()
	b, _ := io.ReadAll(rc)
	if string(b) != "track 3" {
		t.Fatalf("zip content %q", b)
	}
}

func TestPlaylistKeepsFinishedEntries(t *testing.T) {
	e := newEnv(t, nil)
	e.start()
	v := e.wait(e.create("https://media.example/playlist-skip", ytdlp.Options{AllowPlaylist: true, Quality: "audio_only"}).ID, terminal)
	if v.Status != "finished" || v.Error != nil || *v.Title != "Fake List" {
		t.Fatalf("job: %s %+v %v", v.Status, v.Error, v.Title)
	}
	if len(v.Files) != 2 || v.Files[0].Name != "001 - Track 1.mp3" || v.Files[1].Name != "003 - Track 3.mp3" ||
		v.Files[0].Index != 0 || v.Files[1].Index != 1 {
		t.Fatalf("files: %+v", v.Files)
	}
	if len(v.Warnings) != 1 || v.Warnings[0].Code != WarnEntrySkipped || !strings.Contains(v.Warnings[0].Message, "t2: Private video") {
		t.Fatalf("warnings: %+v", v.Warnings)
	}
	if strings.Contains(v.Warnings[0].Message, e.cfg.DeviceDir) {
		t.Fatalf("warning leaks a server path: %q", v.Warnings[0].Message)
	}
	// The failed entry's leftovers are gone; only the finished entries
	// take up space in the device area.
	entries, err := os.ReadDir(e.svc.deviceJobDir(e.userID, v.ID))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, d := range entries {
		names = append(names, d.Name())
	}
	if strings.Join(names, "|") != "001 - Track 1.mp3|003 - Track 3.mp3" {
		t.Fatalf("device folder: %q", names)
	}
	if !slices.Equal(v.Palette, ytdlptest.ThumbnailA) {
		t.Fatalf("palette: %v", v.Palette)
	}
	// The warnings are stored, not only sent once.
	got, err := e.svc.Get(context.Background(), e.userID, v.ID)
	if err != nil || len(got.Warnings) != 1 {
		t.Fatalf("Get: %+v %v", got.Warnings, err)
	}
}

func TestPlaylistWithNoFinishedEntryFails(t *testing.T) {
	e := newEnv(t, nil)
	e.start()
	v := e.wait(e.create("https://media.example/playlist-allfail", ytdlp.Options{AllowPlaylist: true}).ID, terminal)
	if v.Status != "failed" || v.Error == nil || v.Error.Code != "download_failed" || !strings.Contains(v.Error.Message, "Video unavailable") {
		t.Fatalf("job: %s %+v", v.Status, v.Error)
	}
	if len(v.Files) != 0 || len(v.Warnings) != 0 {
		t.Fatalf("files %+v warnings %+v", v.Files, v.Warnings)
	}
}

func TestPlaylistEntryTooLarge(t *testing.T) {
	e := newEnv(t, nil)
	e.start()
	v := e.wait(e.create("https://media.example/playlist-toolarge", ytdlp.Options{AllowPlaylist: true}).ID, terminal)
	if v.Status != "finished" || len(v.Files) != 1 {
		t.Fatalf("job: %s %+v", v.Status, v.Files)
	}
	if len(v.Warnings) != 1 || v.Warnings[0].Code != WarnFileTooLarge || !strings.Contains(v.Warnings[0].Message, "1.0 GiB limit") {
		t.Fatalf("warnings: %+v", v.Warnings)
	}
}

func TestSkippedWarningsAreCapped(t *testing.T) {
	res := ytdlp.Result{ExitCode: 1, ErrorCount: ytdlp.MaxErrors + 5}
	for i := range ytdlp.MaxErrors {
		res.Errors = append(res.Errors, "entry "+strconv.Itoa(i))
	}
	w := skippedWarnings(res, "/staging")
	if len(w) != ytdlp.MaxErrors+1 || w[len(w)-1].Message != "5 more entries couldn't be downloaded." {
		t.Fatalf("warnings: %d, last %+v", len(w), w[len(w)-1])
	}
	// An exit without an ERROR line still says that entries may be missing.
	w = skippedWarnings(ytdlp.Result{ExitCode: 137}, "/staging")
	if len(w) != 1 || !strings.Contains(w[0].Message, "exit code 137") {
		t.Fatalf("warnings: %+v", w)
	}
}

func TestTemporaryFilesIgnored(t *testing.T) {
	e := newEnv(t, nil)
	e.start()
	v := e.wait(e.create("https://media.example/partial", ytdlp.Options{}).ID, terminal)
	if len(v.Files) != 1 || v.Files[0].Name != "Clip.webm" {
		t.Fatalf("files: %+v", v.Files)
	}
}

func TestFailures(t *testing.T) {
	for _, tc := range []struct {
		name, url, code, msgPart string
		mod                      func(*config.Downloads)
	}{
		{"yt-dlp error", "https://media.example/fail", "download_failed", "HTTP Error 404", nil},
		{"unsupported", "https://media.example/unsupported", "unsupported_url", "isn't supported", nil},
		{"too large", "https://media.example/toolarge", "file_too_large", "1.0 GiB limit", nil},
		{"no yt-dlp", "https://media.example/ok", "ytdlp_unavailable", "isn't installed", func(c *config.Downloads) { c.YtdlpPath = "/nonexistent/yt-dlp" }},
		{"disk full", "https://media.example/ok", "insufficient_space", "low on disk space", func(c *config.Downloads) { c.MinFreeBytes = 1 << 62 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, tc.mod)
			e.start()
			v := e.wait(e.create(tc.url, ytdlp.Options{}).ID, terminal)
			if v.Status != "failed" || v.Error == nil || v.Error.Code != tc.code || !strings.Contains(v.Error.Message, tc.msgPart) {
				t.Fatalf("got %s %+v", v.Status, v.Error)
			}
			if strings.Contains(v.Error.Message, e.cfg.DeviceDir) {
				t.Fatalf("error message leaks a server path: %q", v.Error.Message)
			}
			if len(v.Files) != 0 {
				t.Fatalf("files on a failed job: %+v", v.Files)
			}
			e.waitIdle(v.ID)
			if _, err := os.Stat(e.svc.stagingDir(v.ID)); !os.IsNotExist(err) {
				t.Fatal("staging folder left behind")
			}
		})
	}
}

func readPID(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(path); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
				return pid
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("fake yt-dlp did not start")
	return 0
}

func TestCancelRunningJob(t *testing.T) {
	e := newEnv(t, nil)
	e.start()
	pidFile := filepath.Join(t.TempDir(), "pid")
	v := e.create("https://media.example/slow?pid="+pidFile, ytdlp.Options{})
	readPID(t, pidFile)
	e.wait(v.ID, func(v View) bool { return v.Status == "running" && v.Progress.Percent == 1 })

	got, err := e.svc.Cancel(context.Background(), e.userID, v.ID)
	if err != nil || got.Status != "canceled" {
		t.Fatalf("Cancel: %+v %v", got, err)
	}
	e.waitIdle(v.ID)
	v = e.wait(v.ID, terminal)
	if v.Status != "canceled" || v.Error != nil {
		t.Fatalf("after the worker stopped: %+v", v)
	}
	if _, err := os.Stat(e.svc.stagingDir(v.ID)); !os.IsNotExist(err) {
		t.Fatal("staging folder left behind")
	}
	if _, err := e.svc.Cancel(context.Background(), e.userID, v.ID); !errors.Is(err, ErrJobFinished) {
		t.Fatalf("second cancel: %v", err)
	}
}

func TestCancelQueuedJob(t *testing.T) {
	e := newEnv(t, nil) // not started: the job stays queued
	v := e.create("https://media.example/ok", ytdlp.Options{})
	if got, err := e.svc.Cancel(context.Background(), e.userID, v.ID); err != nil || got.Status != "canceled" {
		t.Fatalf("Cancel: %+v %v", got, err)
	}
	if _, err := store.ClaimJob(context.Background(), e.st.W, store.NewTime(time.Now())); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("canceled job claimed: %v", err)
	}
	if _, err := e.svc.Cancel(context.Background(), e.addUser("bob"), v.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another user canceled: %v", err)
	}
}

func TestShutdownRequeues(t *testing.T) {
	e := newEnv(t, nil)
	if err := e.svc.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	pidFile := filepath.Join(t.TempDir(), "pid")
	v := e.create("https://media.example/slow?pid="+pidFile, ytdlp.Options{})
	readPID(t, pidFile)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := e.svc.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	j, _ := store.GetJob(context.Background(), e.st.R, v.ID)
	if j.Status != "queued" || j.StartedAt.Valid {
		t.Fatalf("after shutdown: %s started=%v", j.Status, j.StartedAt)
	}
	if _, err := os.Stat(e.svc.stagingDir(v.ID)); !os.IsNotExist(err) {
		t.Fatal("staging folder left behind")
	}
}

func TestStartRequeuesInterruptedJobs(t *testing.T) {
	e := newEnv(t, nil)
	v := e.create("https://media.example/ok", ytdlp.Options{})
	// Simulate a crash: the job is running but no worker owns it, and its
	// staging folder is still there.
	if _, err := store.ClaimJob(context.Background(), e.st.W, store.NewTime(time.Now())); err != nil {
		t.Fatal(err)
	}
	stale := e.svc.stagingDir(v.ID)
	if err := os.MkdirAll(stale, 0o700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(stale, "junk.part"), []byte("x"), 0o600)

	e.start()
	if v = e.wait(v.ID, terminal); v.Status != "finished" {
		t.Fatalf("interrupted job: %+v", v)
	}
}

func TestQuotaAndDelete(t *testing.T) {
	e := newEnv(t, func(c *config.Downloads) { c.Quota = 10 })
	e.start()
	v := e.wait(e.create("https://media.example/ok", ytdlp.Options{}).ID, terminal) // 22 bytes, over the quota
	_, err := e.svc.Create(context.Background(), Requester{UserID: e.userID}, CreateRequest{URL: "https://media.example/ok"})
	if !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("over quota: %v", err)
	}
	// Another user has their own quota.
	if _, err := e.svc.Create(context.Background(), Requester{UserID: e.addUser("bob")}, CreateRequest{URL: "https://media.example/ok"}); err != nil {
		t.Fatalf("other user: %v", err)
	}

	dir := e.svc.deviceJobDir(e.userID, v.ID)
	if err := e.svc.Delete(context.Background(), e.userID, v.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("device files left after delete")
	}
	if _, err := e.svc.Get(context.Background(), e.userID, v.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted job: %v", err)
	}
	if _, err := e.svc.Create(context.Background(), Requester{UserID: e.userID}, CreateRequest{URL: "https://media.example/ok"}); err != nil {
		t.Fatalf("after freeing space: %v", err)
	}
}

func TestDeleteActiveJob(t *testing.T) {
	e := newEnv(t, nil)
	v := e.create("https://media.example/ok", ytdlp.Options{})
	if err := e.svc.Delete(context.Background(), e.userID, v.ID); !errors.Is(err, ErrJobActive) {
		t.Fatalf("delete queued job: %v", err)
	}
}

func TestRetentionAndJanitor(t *testing.T) {
	e := newEnv(t, func(c *config.Downloads) { c.Retention = time.Hour })
	var skew atomic.Int64
	e.svc.now = func() time.Time { return time.Now().Add(time.Duration(skew.Load())) }
	e.start()
	v := e.wait(e.create("https://media.example/ok", ytdlp.Options{}).ID, terminal)

	// Leftovers the janitor must clean, and things it must not touch.
	orphan := filepath.Join(e.cfg.DeviceDir, strconv.FormatInt(e.userID, 10), "9999")
	ghostUser := filepath.Join(e.cfg.DeviceDir, "4242", "77")
	foreign := filepath.Join(e.cfg.DeviceDir, "not-a-user", "1")
	for _, d := range []string{orphan, ghostUser, foreign} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	e.svc.Janitor(context.Background()) // nothing expired yet
	if _, err := e.svc.OpenFile(context.Background(), Requester{UserID: e.userID}, v.ID, 0); err != nil {
		t.Fatalf("file removed before expiry: %v", err)
	}
	for _, d := range []string{orphan, ghostUser} {
		if _, err := os.Stat(d); !os.IsNotExist(err) {
			t.Errorf("orphan %s not removed", d)
		}
	}
	if _, err := os.Stat(filepath.Dir(ghostUser)); !os.IsNotExist(err) {
		t.Error("empty folder of a deleted user not removed")
	}
	if _, err := os.Stat(foreign); err != nil {
		t.Error("folder with a non-numeric name was removed")
	}

	skew.Store(int64(2 * time.Hour))
	e.svc.Janitor(context.Background())
	if _, err := os.Stat(e.svc.deviceJobDir(e.userID, v.ID)); !os.IsNotExist(err) {
		t.Fatal("expired files not deleted")
	}
	got, _ := e.svc.Get(context.Background(), e.userID, v.ID)
	if got.Status != "finished" || len(got.Files) != 1 || got.Files[0].Available {
		t.Fatalf("expired job view: %+v", got)
	}
	if _, err := e.svc.OpenFile(context.Background(), Requester{UserID: e.userID}, v.ID, 0); !errors.Is(err, ErrFileExpired) {
		t.Fatalf("expired file: %v", err)
	}
}

func TestRetry(t *testing.T) {
	e := newEnv(t, nil)
	e.start()
	v := e.wait(e.create("https://media.example/fail", ytdlp.Options{Quality: "720p"}).ID, terminal)
	e.waitIdle(v.ID)
	r, err := e.svc.Retry(context.Background(), Requester{UserID: e.userID}, v.ID)
	if err != nil || r.Status != "queued" || r.Error != nil || r.Options.Quality != "720p" {
		t.Fatalf("Retry: %+v %v", r, err)
	}
	v = e.wait(v.ID, terminal)
	if v.Status != "failed" {
		t.Fatalf("retried job: %+v", v)
	}
	e.waitIdle(v.ID)

	ok := e.wait(e.create("https://media.example/ok", ytdlp.Options{}).ID, terminal)
	if _, err := e.svc.Retry(context.Background(), Requester{UserID: e.userID}, ok.ID); !errors.Is(err, ErrNotRetryable) {
		t.Fatalf("retry finished job: %v", err)
	}

	// A host-destination job can't be retried by a user who isn't admin
	// (any more).
	id, err := store.InsertJob(context.Background(), e.st.W, store.NewJob{UserID: e.userID,
		Payload: `{"url":"https://media.example/ok"}`, Destination: "Videos", Now: store.NewTime(time.Now())})
	if err != nil {
		t.Fatal(err)
	}
	e.st.W.Exec(`UPDATE jobs SET status='failed' WHERE id=?`, id)
	if _, err := e.svc.Retry(context.Background(), Requester{UserID: e.userID}, id); !errors.Is(err, ErrDestinationForbidden) {
		t.Fatalf("retry into a host folder as a user: %v", err)
	}
}

func TestCreateValidation(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	user := Requester{UserID: e.userID}
	for _, tc := range []struct {
		req   CreateRequest
		field string
	}{
		{CreateRequest{URL: "ftp://x/y"}, "url"},
		{CreateRequest{URL: "file:///etc/passwd"}, "url"},
		{CreateRequest{URL: "https://"}, "url"},
		{CreateRequest{URL: "https://a b/"}, "url"},
		{CreateRequest{URL: "https://x/" + strings.Repeat("a", 2048)}, "url"},
		{CreateRequest{URL: "https://x/", Options: ytdlp.Options{Quality: "8k"}}, "options.quality"},
		{CreateRequest{URL: "https://x/", Subfolder: "Music"}, "subfolder"},
	} {
		var ve *ValidationError
		if _, err := e.svc.Create(ctx, user, tc.req); !errors.As(err, &ve) || ve.Fields[tc.field] == "" {
			t.Errorf("%+v: %v, want a %s error", tc.req, err, tc.field)
		}
	}
	if _, err := e.svc.Create(ctx, user, CreateRequest{URL: "https://x/", Destination: "Videos"}); !errors.Is(err, ErrDestinationForbidden) {
		t.Errorf("user + host destination: %v", err)
	}
	if _, err := e.svc.Create(ctx, Requester{UserID: e.userID, Admin: true}, CreateRequest{URL: "https://x/", Destination: "Nope"}); !errors.Is(err, ErrDestinationNotFound) {
		t.Errorf("admin + unknown destination: %v", err)
	}
	if v, err := e.svc.Create(ctx, user, CreateRequest{URL: "  HTTPS://Example.com/v  "}); err != nil || v.URL != "HTTPS://Example.com/v" {
		t.Errorf("valid URL: %+v %v", v, err)
	}
}

func TestPrivateAddressBlocked(t *testing.T) {
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl not installed")
	}
	e := newEnv(t, nil)
	e.start()
	v := e.wait(e.create("https://media.example/fetch?url=http://127.0.0.1:1/", ytdlp.Options{}).ID, terminal)
	if v.Status != "failed" || v.Error.Code != "private_address_blocked" || !strings.Contains(v.Error.Message, "127.0.0.1") {
		t.Fatalf("SSRF attempt: %s %+v", v.Status, v.Error)
	}
}

func TestLegacyJobView(t *testing.T) {
	e := newEnv(t, nil)
	_, err := e.st.W.Exec(`INSERT INTO jobs (user_id, job_type, status, payload, result, error, progress, created_at, destination_type)
		VALUES (?, 'download', 'failed', ?, ?, 'Download failed. The URL may be unavailable or restricted.', 15, ?, 'local')`,
		e.userID, `{"url":"https://old.example/v","quality":"720p","embed_music_metadata":true,"write_thumbnail":true,"destination_type":"local"}`,
		`{"title":"Old","filepath":"/app/downloads/1/Old.mp4"}`, store.NewTime(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	list, total, err := e.svc.List(context.Background(), e.userID, "", 1, 20)
	if err != nil || total != 1 {
		t.Fatalf("List: %d %v", total, err)
	}
	v := list[0]
	if v.URL != "https://old.example/v" || v.Options.Quality != "720p" || !v.Options.EmbedMetadata || !v.Options.EmbedThumbnail ||
		v.Error.Code != "download_failed" || *v.Title != "Old" || v.Files == nil || len(v.Files) != 0 ||
		v.Palette == nil || len(v.Palette) != 0 {
		t.Fatalf("legacy job: %+v", v)
	}
}

// gatedLocator is a locator that has no binary until opened, like the
// yt-dlp manager on first run.
type gatedLocator struct {
	ytdlp.StaticLocator
	ready atomic.Bool
}

func (g *gatedLocator) Ready(context.Context) bool { return g.ready.Load() }

func TestJobsWaitForYtdlp(t *testing.T) {
	e := newEnv(t, nil)
	gate := &gatedLocator{StaticLocator: ytdlp.StaticLocator{Path: e.fake}}
	e.svc.locator = gate
	e.start()

	v := e.create("https://media.example/ok", ytdlp.Options{})
	if v.Stage != StageWaitingYtdlp {
		t.Fatalf("stage on create = %q, want %s", v.Stage, StageWaitingYtdlp)
	}
	// The workers must leave the job alone while yt-dlp isn't ready.
	time.Sleep(200 * time.Millisecond)
	got, err := e.svc.Get(context.Background(), e.userID, v.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "queued" || got.Stage != StageWaitingYtdlp {
		t.Fatalf("while not ready: status %s stage %s", got.Status, got.Stage)
	}
	list, _, err := e.svc.List(context.Background(), e.userID, "", 1, 20)
	if err != nil || len(list) != 1 || list[0].Stage != StageWaitingYtdlp {
		t.Fatalf("list: %+v %v", list, err)
	}

	gate.ready.Store(true)
	e.svc.WakeAll()
	done := e.wait(v.ID, terminal)
	if done.Status != "finished" {
		t.Fatalf("after ready: %+v", done)
	}
}
