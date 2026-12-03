package ytdlp_test

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/ytdlp"
	"github.com/PeterKelemen2/VortexDL/internal/ytdlp/ytdlptest"
)

func baseConfig(t *testing.T, url string) ytdlp.RunConfig {
	dir := t.TempDir()
	staging := filepath.Join(dir, "1")
	if err := os.Mkdir(staging, 0o700); err != nil {
		t.Fatal(err)
	}
	return ytdlp.RunConfig{
		Binary: ytdlptest.Binary(t), URL: url, Dir: staging, InfoFile: staging + ".jsonl",
		Proxy: "http://u:p@127.0.0.1:9", MaxFileSize: 1 << 30, PlaylistMaxItems: 50,
		CacheDir: filepath.Join(dir, "cache"), Env: ytdlp.Env(dir),
	}
}

func TestArgs(t *testing.T) {
	c := ytdlp.RunConfig{URL: "-o/etc/passwd", Dir: "/s/1", InfoFile: "/s/50%.jsonl", Proxy: "http://u:p@127.0.0.1:1",
		MaxFileSize: 1000, PlaylistMaxItems: 25, CacheDir: "/c"}
	a := ytdlp.Args(c)
	if a[len(a)-2] != "--" || a[len(a)-1] != "-o/etc/passwd" {
		t.Fatalf("URL must come last, after --: %q", a[len(a)-2:])
	}
	for _, want := range []string{"--ignore-config", "--no-plugin-dirs", "--no-exec", "--no-playlist", "--downloader"} {
		if !slices.Contains(a, want) {
			t.Errorf("missing %s in %q", want, a)
		}
	}
	joined := strings.Join(a, " ")
	for _, want := range []string{"--proxy http://u:p@127.0.0.1:1", "--max-filesize 1000", "--paths home:/s/1",
		"--paths temp:/s/1", " /s/50%%.jsonl ", "--format bestvideo+bestaudio/best"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in %s", want, joined)
		}
	}

	c.Options = ytdlp.Options{Quality: "audio_only", AudioFormat: "flac", Container: "mkv", AllowPlaylist: true,
		EmbedSubtitles: true, EmbedMetadata: true, EmbedThumbnail: true}
	joined = strings.Join(ytdlp.Args(c), " ")
	for _, want := range []string{"--extract-audio --audio-format flac", "--yes-playlist --playlist-items 1:25",
		"--embed-subs", "--embed-metadata --embed-chapters", "--embed-thumbnail"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in %s", want, joined)
		}
	}
	if strings.Contains(joined, "--merge-output-format") {
		t.Error("container applied to an audio-only job")
	}
	c.Options = ytdlp.Options{Quality: "720p", Container: "mp4"}
	if joined = strings.Join(ytdlp.Args(c), " "); !strings.Contains(joined, "--merge-output-format mp4") || !strings.Contains(joined, "height<=720") {
		t.Errorf("720p mp4: %s", joined)
	}
}

func TestValidateOptions(t *testing.T) {
	if errs := (ytdlp.Options{}).WithDefaults().Validate(); errs != nil {
		t.Fatalf("defaults invalid: %v", errs)
	}
	errs := ytdlp.Options{Quality: "4k", AudioFormat: "ogg", Container: "avi"}.Validate()
	if len(errs) != 3 {
		t.Fatalf("errors: %v", errs)
	}
}

func TestRunSuccess(t *testing.T) {
	c := baseConfig(t, "https://media.example/ok")
	var mu sync.Mutex
	var got []ytdlp.Progress
	res, err := ytdlp.Run(context.Background(), c, func(p ytdlp.Progress) {
		mu.Lock()
		got = append(got, p)
		mu.Unlock()
	})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("Run: %v exit=%d stderr=%q", err, res.ExitCode, res.StderrTail)
	}
	if len(res.Infos) != 1 || res.Infos[0].Title != "Fake Video" || *res.Infos[0].Duration != 12.5 {
		t.Fatalf("infos: %+v", res.Infos)
	}
	if len(got) != 4 {
		t.Fatalf("progress updates: %+v", got)
	}
	if got[1].Percent != 50 || *got[1].Speed != 250.5 || *got[1].ETA != 2 || *got[1].Total != 22 {
		t.Fatalf("progress 2: %+v", got[1])
	}
	if got[2].Percent != 99 {
		t.Fatalf("finished download must stay below 100 until the job finishes: %d", got[2].Percent)
	}
	if got[3].Stage != ytdlp.StagePostprocessing {
		t.Fatalf("merger line: %+v", got[3])
	}
}

func TestRunPlaylistProgress(t *testing.T) {
	c := baseConfig(t, "https://media.example/playlist")
	c.Options.AllowPlaylist = true
	var pcts []int
	res, err := ytdlp.Run(context.Background(), c, func(p ytdlp.Progress) { pcts = append(pcts, p.Percent) })
	if err != nil || res.ExitCode != 0 || len(res.Infos) != 3 {
		t.Fatalf("Run: %v %+v", err, res)
	}
	if !slices.Equal(pcts, []int{16, 50, 83}) {
		t.Fatalf("overall playlist percent: %v", pcts)
	}
}

func TestRunErrors(t *testing.T) {
	c := baseConfig(t, "https://media.example/fail")
	res, err := ytdlp.Run(context.Background(), c, nil)
	if err != nil || res.ExitCode != 1 || !strings.HasPrefix(res.Error, "[generic] Unable to download webpage: HTTP Error 404") {
		t.Fatalf("fail: %v %+v", err, res)
	}
	c = baseConfig(t, "https://media.example/toolarge")
	if res, _ := ytdlp.Run(context.Background(), c, nil); res.ExitCode != 0 || !res.TooLarge {
		t.Fatalf("toolarge: %+v", res)
	}
	c = baseConfig(t, "https://media.example/ok")
	c.Binary = filepath.Join(t.TempDir(), "missing")
	if _, err := ytdlp.Run(context.Background(), c, nil); err == nil {
		t.Fatal("missing binary started")
	}
}

// processGone reports whether pid has exited (a zombie counts as gone).
func processGone(pid int) bool {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return true
	}
	fields := strings.Fields(string(b[strings.LastIndexByte(string(b), ')')+1:]))
	return len(fields) > 0 && (fields[0] == "Z" || fields[0] == "X")
}

func TestCancelKillsProcessGroup(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("process groups are only managed on Linux")
	}
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	c := baseConfig(t, "https://media.example/slow?pid="+pidFile)
	ctx, cancel := context.WithCancelCause(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := ytdlp.Run(ctx, c, nil)
		done <- err
	}()
	var pid int
	deadline := time.Now().Add(5 * time.Second)
	for pid == 0 && time.Now().Before(deadline) {
		if b, err := os.ReadFile(pidFile); err == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("fake yt-dlp did not start its child")
	}
	cause := context.Canceled
	cancel(cause)
	select {
	case err := <-done:
		if err != cause {
			t.Fatalf("Run returned %v, want the cancel cause", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	deadline = time.Now().Add(5 * time.Second)
	for !processGone(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("child process %d survived the cancel", pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestStaticLocator(t *testing.T) {
	l := &ytdlp.StaticLocator{Path: ytdlptest.Binary(t)}
	b, err := l.Locate(context.Background())
	if err != nil || b.Version != ytdlptest.Version {
		t.Fatalf("Locate: %+v %v", b, err)
	}
	l = &ytdlp.StaticLocator{Path: filepath.Join(t.TempDir(), "nope")}
	if _, err := l.Locate(context.Background()); err == nil {
		t.Fatal("missing binary located")
	}
}
