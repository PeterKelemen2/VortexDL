package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/audit"
	"github.com/PeterKelemen2/VortexDL/internal/library"
	"github.com/PeterKelemen2/VortexDL/internal/store"
	"github.com/PeterKelemen2/VortexDL/internal/ytdlp"
	"github.com/PeterKelemen2/VortexDL/internal/ytdlp/ytdlptest"
)

func (e *env) setRole(userID int64, role string) {
	e.t.Helper()
	if _, err := e.st.W.Exec(`UPDATE users SET role_id = (SELECT id FROM roles WHERE name = ?) WHERE id = ?`, role, userID); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) admin() Requester { return Requester{UserID: e.userID, Admin: true} }

func (e *env) createIn(url, dest, sub string, opts ytdlp.Options) View {
	e.t.Helper()
	v, err := e.svc.Create(context.Background(), e.admin(), CreateRequest{URL: url, Options: opts, Destination: dest, Subfolder: sub})
	if err != nil {
		e.t.Fatal(err)
	}
	return v
}

func (e *env) libraryFiles() []string {
	e.t.Helper()
	root := e.cfg.Destinations[0].Path
	var out []string
	filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == library.StagingDir {
			return filepath.SkipDir
		}
		if !d.IsDir() {
			rel, _ := filepath.Rel(root, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	return out
}

func (e *env) stagingEntries() []os.DirEntry {
	entries, _ := os.ReadDir(filepath.Join(e.cfg.Destinations[0].Path, library.StagingDir))
	return entries
}

func TestDownloadToDestination(t *testing.T) {
	e := newEnv(t, nil)
	e.setRole(e.userID, "admin")
	e.start()

	v := e.wait(e.createIn("https://media.example/ok", "Videos", "Movies/New/", ytdlp.Options{}).ID, terminal)
	if v.Status != "finished" || *v.Subfolder != "Movies/New" || v.FilesExpireAt != nil {
		t.Fatalf("job: %+v %+v", v, v.Error)
	}
	if !slices.Equal(v.Palette, ytdlptest.ThumbnailA) {
		t.Fatalf("palette: %v", v.Palette)
	}
	if len(v.Files) != 1 || *v.Files[0].RelativePath != "Movies/New/Fake Video.mp4" || v.Files[0].Name != "Fake Video.mp4" || !v.Files[0].Available {
		t.Fatalf("files: %+v", v.Files)
	}
	b, err := os.ReadFile(filepath.Join(e.cfg.Destinations[0].Path, "Movies", "New", "Fake Video.mp4"))
	if err != nil || string(b) != "video-bytes-0123456789" {
		t.Fatalf("file in the library: %q %v", b, err)
	}
	if n := len(e.stagingEntries()); n != 0 {
		t.Fatalf("%d staging entries left", n)
	}

	// The same title again: a new name, the first file untouched.
	v2 := e.wait(e.createIn("https://media.example/ok", "Videos", "Movies/New", ytdlp.Options{}).ID, terminal)
	if *v2.Files[0].RelativePath != "Movies/New/Fake Video (1).mp4" {
		t.Fatalf("second download: %+v", v2.Files)
	}
	if got := strings.Join(e.libraryFiles(), ","); got != "Movies/New/Fake Video (1).mp4,Movies/New/Fake Video.mp4" {
		t.Fatalf("library: %s", got)
	}

	// Served to the admin through the destination root; not to others.
	f, err := e.svc.OpenFile(context.Background(), e.admin(), v.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if readAll(t, f) != "video-bytes-0123456789" {
		t.Fatal("wrong content")
	}
	if _, err := e.svc.OpenFile(context.Background(), Requester{UserID: e.userID}, v.ID, 0); !errors.Is(err, ErrDestinationForbidden) {
		t.Fatalf("demoted owner opened a library file: %v", err)
	}

	// Audit row with the destination and the relative paths.
	var details string
	err = e.st.R.QueryRow(`SELECT details FROM audit_logs WHERE action = ? AND target_id = ?`, audit.JobCompletedToDestination, v.ID).Scan(&details)
	if err != nil {
		t.Fatal(err)
	}
	var d map[string]any
	json.Unmarshal([]byte(details), &d)
	if d["destination"] != "Videos" || d["subfolder"] != "Movies/New" || d["files"].([]any)[0] != "Movies/New/Fake Video.mp4" {
		t.Fatalf("audit details: %s", details)
	}

	// Deleting the job never touches the library; host files don't count
	// toward the device quota.
	if used, _ := store.DeviceBytesInUse(context.Background(), e.st.R, e.userID); used != 0 {
		t.Fatalf("host files counted in the quota: %d", used)
	}
	if err := e.svc.Delete(context.Background(), e.userID, v.ID); err != nil {
		t.Fatal(err)
	}
	if len(e.libraryFiles()) != 2 {
		t.Fatal("deleting the job removed library files")
	}
}

func TestPlaylistToDestination(t *testing.T) {
	e := newEnv(t, nil)
	e.setRole(e.userID, "admin")
	e.start()
	v := e.wait(e.createIn("https://media.example/playlist", "Videos", "Music", ytdlp.Options{AllowPlaylist: true, Quality: "audio_only"}).ID, terminal)
	if v.Status != "finished" || len(v.Files) != 3 || *v.Files[2].RelativePath != "Music/Fake List/003 - Track 3.mp3" {
		t.Fatalf("playlist: %+v %+v", v, v.Files)
	}
	name, write, err := e.svc.Archive(context.Background(), e.admin(), v.ID)
	if err != nil || name != "Fake List.zip" || write == nil {
		t.Fatalf("archive: %q %v", name, err)
	}
}

func TestPlaylistToDestinationKeepsFinishedEntries(t *testing.T) {
	e := newEnv(t, nil)
	e.setRole(e.userID, "admin")
	e.start()
	v := e.wait(e.createIn("https://media.example/playlist-skip", "Videos", "Music", ytdlp.Options{AllowPlaylist: true, Quality: "audio_only"}).ID, terminal)
	if v.Status != "finished" || len(v.Files) != 2 || len(v.Warnings) != 1 {
		t.Fatalf("job: %s %+v %+v %+v", v.Status, v.Error, v.Files, v.Warnings)
	}
	got := strings.Join(e.libraryFiles(), "|")
	if got != "Music/Fake List/001 - Track 1.mp3|Music/Fake List/003 - Track 3.mp3" {
		t.Fatalf("library: %q", got)
	}
	if msg := v.Warnings[0].Message; strings.Contains(msg, e.cfg.Destinations[0].Path) {
		t.Fatalf("warning leaks a server path: %q", msg)
	}
	e.waitIdle(v.ID)
	if n := len(e.stagingEntries()); n != 0 {
		t.Fatalf("%d staging entries left", n)
	}
}

func TestUserDemotedWhileQueued(t *testing.T) {
	e := newEnv(t, nil)
	e.setRole(e.userID, "admin")
	v := e.createIn("https://media.example/ok", "Videos", "", ytdlp.Options{})
	e.setRole(e.userID, "user")
	e.start()
	v = e.wait(v.ID, terminal)
	if v.Status != "failed" || v.Error.Code != "destination_forbidden" {
		t.Fatalf("job of a demoted user: %s %+v", v.Status, v.Error)
	}
	if files := e.libraryFiles(); len(files) != 0 {
		t.Fatalf("library changed: %v", files)
	}
	if _, err := e.svc.Retry(context.Background(), Requester{UserID: e.userID}, v.ID); !errors.Is(err, ErrDestinationForbidden) {
		t.Fatalf("retry by the demoted user: %v", err)
	}
}

func TestUserDemotedWhileRunning(t *testing.T) {
	e := newEnv(t, nil)
	e.setRole(e.userID, "admin")
	e.start()
	gate := filepath.Join(t.TempDir(), "go")
	v := e.createIn("https://media.example/wait?file="+gate, "Videos", "", ytdlp.Options{})
	e.wait(v.ID, func(v View) bool { return v.Status == "running" && v.Progress.Percent == 1 })
	e.setRole(e.userID, "user")
	os.WriteFile(gate, nil, 0o600)
	v = e.wait(v.ID, terminal)
	if v.Status != "failed" || v.Error.Code != "destination_forbidden" {
		t.Fatalf("job of a user demoted mid-download: %s %+v", v.Status, v.Error)
	}
	e.waitIdle(v.ID)
	if files := e.libraryFiles(); len(files) != 0 {
		t.Fatalf("library changed: %v", files)
	}
	if n := len(e.stagingEntries()); n != 0 {
		t.Fatalf("%d staging entries left", n)
	}
}

func TestCancelLeavesLibraryUntouched(t *testing.T) {
	e := newEnv(t, nil)
	e.setRole(e.userID, "admin")
	os.WriteFile(filepath.Join(e.cfg.Destinations[0].Path, "existing.mp4"), []byte("keep"), 0o644)
	e.start()
	pidFile := filepath.Join(t.TempDir(), "pid")
	v := e.createIn("https://media.example/slow?pid="+pidFile, "Videos", "Shows", ytdlp.Options{})
	readPID(t, pidFile)
	if _, err := e.svc.Cancel(context.Background(), e.userID, v.ID); err != nil {
		t.Fatal(err)
	}
	e.waitIdle(v.ID)
	if got := strings.Join(e.libraryFiles(), ","); got != "existing.mp4" {
		t.Fatalf("library after cancel: %s", got)
	}
	if n := len(e.stagingEntries()); n != 0 {
		t.Fatalf("%d staging entries left", n)
	}
}

func TestNoCancelWhileMoving(t *testing.T) {
	e := newEnv(t, nil) // not started: the job's states are set by hand
	e.setRole(e.userID, "admin")
	v := e.createIn("https://media.example/ok", "Videos", "", ytdlp.Options{})
	ctx := context.Background()
	if _, err := store.ClaimJob(ctx, e.st.W, store.NewTime(time.Now())); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkJobMoving(ctx, e.st.W, v.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.svc.Get(ctx, e.userID, v.ID); got.Stage != StageMoving {
		t.Fatalf("stage: %s", got.Stage)
	}
	if _, err := e.svc.Cancel(ctx, e.userID, v.ID); !errors.Is(err, ErrJobMoving) {
		t.Fatalf("cancel while moving: %v", err)
	}
	// A canceled job can't start moving.
	v2 := e.createIn("https://media.example/ok", "Videos", "", ytdlp.Options{})
	store.ClaimJob(ctx, e.st.W, store.NewTime(time.Now()))
	if _, err := e.svc.Cancel(ctx, e.userID, v2.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkJobMoving(ctx, e.st.W, v2.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("moving a canceled job: %v", err)
	}
	// A restart clears the stage.
	store.RequeueRunningJobs(ctx, e.st.W)
	if j, _ := store.GetJob(ctx, e.st.R, v.ID); j.Stage.Valid || j.Status != store.JobQueued {
		t.Fatalf("after requeue: %+v", j)
	}
}

func TestDestinationUnavailable(t *testing.T) {
	e := newEnv(t, nil)
	e.setRole(e.userID, "admin")
	e.start()
	// Unmounted (gone) while the server runs.
	os.RemoveAll(e.cfg.Destinations[0].Path)
	v := e.wait(e.createIn("https://media.example/ok", "Videos", "", ytdlp.Options{}).ID, terminal)
	if v.Status != "failed" || v.Error.Code != "destination_unavailable" {
		t.Fatalf("missing mount: %s %+v", v.Status, v.Error)
	}
	// Removed from DESTINATIONS after the job was queued.
	id, _ := store.InsertJob(context.Background(), e.st.W, store.NewJob{UserID: e.userID,
		Payload: `{"url":"https://media.example/ok"}`, Destination: "Gone", Now: store.NewTime(time.Now())})
	e.svc.signal()
	if v := e.wait(id, terminal); v.Status != "failed" || v.Error.Code != "destination_unavailable" || !strings.Contains(v.Error.Message, "no longer exists") {
		t.Fatalf("removed destination: %s %+v", v.Status, v.Error)
	}
}

func TestDestinationValidation(t *testing.T) {
	e := newEnv(t, nil)
	root := e.cfg.Destinations[0].Path
	os.Symlink(t.TempDir(), filepath.Join(root, "escape"))
	os.WriteFile(filepath.Join(root, "file.mp4"), nil, 0o644)
	var ve *ValidationError
	for _, sub := range []string{"../x", "/abs", ".vortexdl-staging", "a/./b", "escape", "escape/deeper", "file.mp4", "file.mp4/x"} {
		_, err := e.svc.Create(context.Background(), e.admin(), CreateRequest{URL: "https://x/", Destination: "Videos", Subfolder: sub})
		if !errors.As(err, &ve) || ve.Fields["subfolder"] == "" {
			t.Errorf("subfolder %q: %v", sub, err)
		}
	}
	if _, err := e.svc.Create(context.Background(), e.admin(), CreateRequest{URL: "https://x/", Destination: "Videos", Subfolder: "new/folder"}); err != nil {
		t.Errorf("missing subfolder (created later): %v", err)
	}
}

func TestCreateFolder(t *testing.T) {
	e := newEnv(t, nil)
	actor := audit.Actor{Type: audit.ActorUser, UserID: e.userID, Username: "alice", IP: "192.168.1.5"}
	got, err := e.svc.CreateFolder(context.Background(), actor, "Videos", "Shows/New")
	if err != nil || got != "Shows/New" {
		t.Fatalf("CreateFolder: %q %v", got, err)
	}
	var n int
	e.st.R.QueryRow(`SELECT count(*) FROM audit_logs WHERE action = ? AND details LIKE '%Shows/New%' AND ip_address = '192.168.1.5'`,
		audit.DestinationFolderCreated).Scan(&n)
	if n != 1 {
		t.Fatal("no audit row")
	}
	e.svc.cfg.AllowCreateFolders = false
	if _, err := e.svc.CreateFolder(context.Background(), actor, "Videos", "Other"); !errors.Is(err, ErrFolderCreation) {
		t.Fatalf("disabled: %v", err)
	}
	if _, err := e.svc.CreateFolder(context.Background(), actor, "Nope", "Other"); !errors.Is(err, library.ErrNotFound) {
		t.Fatalf("unknown destination: %v", err)
	}
}
