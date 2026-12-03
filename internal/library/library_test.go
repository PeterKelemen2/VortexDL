package library

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/PeterKelemen2/VortexDL/internal/config"
)

func newLib(t *testing.T) (*Library, string) {
	t.Helper()
	dir := t.TempDir()
	l := New([]config.Destination{{Name: "Videos", Path: dir}}, 3, false)
	if err := l.Check(); err != nil {
		t.Fatal(err)
	}
	return l, dir
}

func TestCleanSubfolder(t *testing.T) {
	ok := map[string]string{
		"":                 "",
		"Music":            "Music",
		"Music/Album/":     "Music/Album",
		"a//b":             "a/b",
		"Ünïcode/日本":       "Ünïcode/日本",
		"with space/x-y_z": "with space/x-y_z",
		"a.b/c..d":         "a.b/c..d",
	}
	for in, want := range ok {
		if got, err := CleanSubfolder(in, false); err != nil || got != want {
			t.Errorf("CleanSubfolder(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"/abs", "..", "a/../b", "./a", "a/.", ".hidden", "a/.vortexdl-staging", `a\b`,
		"a\x00b", "a\nb", "\xff", strings.Repeat("x", 256), strings.Repeat("a/", 600)} {
		if got, err := CleanSubfolder(in, false); err == nil {
			t.Errorf("CleanSubfolder(%q) = %q, want an error", in, got)
		}
	}
	for _, in := range []string{"a:b", "what?", "trailing.", "trailing ", `q"uote`} {
		if _, err := CleanSubfolder(in, true); err == nil {
			t.Errorf("windows mode accepted %q", in)
		}
		if _, err := CleanSubfolder(in, false); err != nil {
			t.Errorf("default mode rejected %q: %v", in, err)
		}
	}
}

func FuzzCleanSubfolder(f *testing.F) {
	for _, s := range []string{"", "a/b", "../x", "a/../../b", "/etc", "a//b/", ".x", "a\\..\\b", "日本/x", "a\x00", "%2e%2e/x"} {
		f.Add(s, false)
		f.Add(s, true)
	}
	root := "/srv/media"
	f.Fuzz(func(t *testing.T, s string, windows bool) {
		got, err := CleanSubfolder(s, windows)
		if err != nil {
			return
		}
		if len(got) > 1024 || !utf8.ValidString(got) || strings.HasPrefix(got, "/") || strings.Contains(got, "\\") {
			t.Fatalf("%q -> %q", s, got)
		}
		for _, seg := range strings.Split(got, "/") {
			if got != "" && (seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") || len(seg) > 255) {
				t.Fatalf("%q -> %q has bad segment %q", s, got, seg)
			}
		}
		joined := filepath.Join(root, filepath.FromSlash(got))
		if rel, err := filepath.Rel(root, joined); err != nil || strings.HasPrefix(rel, "..") {
			t.Fatalf("%q -> %q escapes the root (%s)", s, got, joined)
		}
		if again, err := CleanSubfolder(got, windows); err != nil || again != got {
			t.Fatalf("not idempotent: %q -> %q -> %q, %v", s, got, again, err)
		}
	})
}

func TestSafeName(t *testing.T) {
	for in, want := range map[string]string{
		"My Playlist":            "My Playlist",
		"../../etc":              "_.._etc",
		"..":                     "Playlist",
		" .hidden. ":             "hidden",
		"a/b\\c\x00d":            "a_b_c_d",
		"":                       "Playlist",
		strings.Repeat("é", 150): strings.Repeat("é", 100),
	} {
		if got := SafeName(in, false); got != want {
			t.Errorf("SafeName(%q) = %q, want %q", in, got, want)
		}
	}
	if got := SafeName(`Best of: "2026"?`, true); got != "Best of_ _2026__" {
		t.Errorf("windows SafeName = %q", got)
	}
}

func TestParseDestinations(t *testing.T) {
	d, err := config.ParseDestinations("Videos=/media/videos, Music = /media/music/")
	if err != nil || len(d) != 2 || d[1] != (config.Destination{Name: "Music", Path: "/media/music"}) {
		t.Fatalf("%+v %v", d, err)
	}
	for _, bad := range []string{"Videos", "=/x", "V=relative", "device=/x", "Dev/ice=/x", "A=/x,a=/y",
		"A=/media,B=/media/music", "A=/m,B=/m", strings.Repeat("n", 65) + "=/x"} {
		if _, err := config.ParseDestinations(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestCheck(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	os.WriteFile(file, nil, 0o600)
	l := New([]config.Destination{{Name: "A", Path: filepath.Join(dir, "missing")}, {Name: "B", Path: file}}, 10, false)
	err := l.Check()
	if err == nil || !strings.Contains(err.Error(), `"A"`) || !strings.Contains(err.Error(), `"B"`) {
		t.Fatalf("Check: %v", err)
	}
	if os.Geteuid() != 0 {
		ro := filepath.Join(dir, "ro")
		os.Mkdir(ro, 0o500)
		if err := New([]config.Destination{{Name: "RO", Path: ro}}, 10, false).Check(); err == nil {
			t.Fatal("read-only destination accepted")
		}
	}
}

func TestBrowse(t *testing.T) {
	l, dir := newLib(t)
	for _, d := range []string{"b", "A", "c", "d/inner", ".hidden"} {
		os.MkdirAll(filepath.Join(dir, d), 0o755)
	}
	os.WriteFile(filepath.Join(dir, "file.mp4"), nil, 0o644)
	outside := t.TempDir()
	os.Symlink(outside, filepath.Join(dir, "escape"))
	os.Symlink("d", filepath.Join(dir, "inside-link"))                       // relative: followed
	os.Symlink(filepath.Join(dir, "c"), filepath.Join(dir, "absolute-link")) // absolute: os.Root never follows these

	res, err := l.Browse("Videos", "")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range res.Folders {
		names = append(names, f.Name)
		if f.ModifiedAt == nil {
			t.Errorf("%s: no modified_at", f.Name)
		}
	}
	// 5 visible folders (A b c d inside-link), capped at 3.
	if strings.Join(names, ",") != "A,b,c" || !res.Truncated {
		t.Fatalf("root: %v truncated=%v", names, res.Truncated)
	}
	res, err = l.Browse("Videos", "d/")
	if err != nil || res.Path != "d" || len(res.Folders) != 1 || res.Folders[0].Name != "inner" || res.Truncated {
		t.Fatalf("d: %+v %v", res, err)
	}
	if _, err := l.Browse("Videos", "escape"); !errors.Is(err, ErrFolderNotFound) {
		t.Fatalf("symlink out of the destination: %v", err)
	}
	if res, err := l.Browse("Videos", "inside-link"); err != nil || len(res.Folders) != 1 {
		t.Fatalf("symlink inside the destination: %+v %v", res, err)
	}
	if _, err := l.Browse("Videos", "absolute-link"); !errors.Is(err, ErrFolderNotFound) {
		t.Fatalf("absolute symlink: %v", err)
	}
	for _, p := range []string{"missing", "file.mp4"} {
		if _, err := l.Browse("Videos", p); !errors.Is(err, ErrFolderNotFound) {
			t.Errorf("%s: %v", p, err)
		}
	}
	var pe *PathError
	if _, err := l.Browse("Videos", "../"); !errors.As(err, &pe) {
		t.Fatalf("..: %v", err)
	}
	if _, err := l.Browse("Nope", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown destination: %v", err)
	}
}

func TestMkdir(t *testing.T) {
	l, dir := newLib(t)
	got, err := l.Mkdir("Videos", "Shows/New Show/")
	if err != nil || got != "Shows/New Show" {
		t.Fatalf("Mkdir: %q %v", got, err)
	}
	if fi, err := os.Stat(filepath.Join(dir, "Shows", "New Show")); err != nil || !fi.IsDir() {
		t.Fatal("folder not created")
	}
	if _, err := l.Mkdir("Videos", "Shows/New Show"); !errors.Is(err, ErrFolderExists) {
		t.Fatalf("existing: %v", err)
	}
	outside := t.TempDir()
	os.Symlink(outside, filepath.Join(dir, "escape"))
	var pe *PathError
	if _, err := l.Mkdir("Videos", "escape/x"); !errors.As(err, &pe) {
		t.Fatalf("through a symlink out: %v", err)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatal("folder created outside the destination")
	}
	for _, bad := range []string{"", "../x", ".staging"} {
		if _, err := l.Mkdir("Videos", bad); !errors.As(err, &pe) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

// stage puts files into a job's staging folder.
func stage(t *testing.T, l *Library, id int64, files map[string]string) {
	t.Helper()
	p, err := l.StagingPath("Videos", id)
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		full := filepath.Join(p, filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(full), 0o700)
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMoveNeverOverwrites(t *testing.T) {
	l, dir := newLib(t)
	os.MkdirAll(filepath.Join(dir, "Music"), 0o755)
	os.WriteFile(filepath.Join(dir, "Music", "Song.mp3"), []byte("original"), 0o644)
	os.WriteFile(filepath.Join(dir, "Music", "Song (1).mp3"), []byte("original 1"), 0o644)

	stage(t, l, 7, map[string]string{"Song.mp3": "new", "Other.mp3": "other"})
	got, err := l.Move(MoveRequest{Destination: "Videos", JobID: 7, Subfolder: "Music", Files: []string{"Song.mp3", "Other.mp3"}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "Music/Song (2).mp3,Music/Other.mp3" {
		t.Fatalf("paths: %v", got)
	}
	for name, want := range map[string]string{"Song.mp3": "original", "Song (1).mp3": "original 1", "Song (2).mp3": "new", "Other.mp3": "other"} {
		if b, _ := os.ReadFile(filepath.Join(dir, "Music", name)); string(b) != want {
			t.Errorf("%s = %q, want %q", name, b, want)
		}
	}
	if entries, _ := os.ReadDir(filepath.Join(dir, StagingDir, "7")); len(entries) != 0 {
		t.Fatalf("staging not emptied: %v", entries)
	}
}

func TestMovePlaylistFolder(t *testing.T) {
	l, dir := newLib(t)
	stage(t, l, 8, map[string]string{"001 - A.mp3": "a", "002 - B.mp3": "b"})
	got, err := l.Move(MoveRequest{Destination: "Videos", JobID: 8, Subfolder: "Music", Folder: "Mix/2026: best?",
		Files: []string{"001 - A.mp3", "002 - B.mp3"}})
	if err != nil {
		t.Fatal(err)
	}
	if got[0] != "Music/Mix_2026: best?/001 - A.mp3" {
		t.Fatalf("paths: %v", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "Music", "Mix_2026: best?", "002 - B.mp3")); err != nil {
		t.Fatal(err)
	}
}

func TestMoveRefusesSymlinkOutside(t *testing.T) {
	l, dir := newLib(t)
	outside := t.TempDir()
	os.Symlink(outside, filepath.Join(dir, "escape"))
	stage(t, l, 9, map[string]string{"x.mp4": "x"})
	if _, err := l.Move(MoveRequest{Destination: "Videos", JobID: 9, Subfolder: "escape", Files: []string{"x.mp4"}}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("move through a symlink out: %v", err)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatal("file written outside the destination")
	}
}

func TestMoveRollsBack(t *testing.T) {
	l, dir := newLib(t)
	stage(t, l, 10, map[string]string{"a.mp4": "a"})
	// The second file doesn't exist in staging, so its move fails.
	if _, err := l.Move(MoveRequest{Destination: "Videos", JobID: 10, Files: []string{"a.mp4", "missing.mp4"}}); err == nil {
		t.Fatal("move of a missing file succeeded")
	}
	if _, err := os.Stat(filepath.Join(dir, "a.mp4")); !os.IsNotExist(err) {
		t.Fatal("partial move left a file in the library")
	}
	if _, err := os.Stat(filepath.Join(dir, StagingDir, "10", "a.mp4")); err != nil {
		t.Fatal("file not returned to staging")
	}
}

func TestCleanStaging(t *testing.T) {
	l, dir := newLib(t)
	stage(t, l, 1, map[string]string{"a": "a"})
	stage(t, l, 2, map[string]string{"b": "b"})
	os.WriteFile(filepath.Join(dir, StagingDir, "2.jsonl"), nil, 0o600)
	os.WriteFile(filepath.Join(dir, "keep.mp4"), nil, 0o644)
	l.CleanStaging(func(id int64) bool { return id == 1 })
	entries, _ := os.ReadDir(filepath.Join(dir, StagingDir))
	if len(entries) != 1 || entries[0].Name() != "1" {
		t.Fatalf("staging after cleaning: %v", entries)
	}
	if _, err := os.Stat(filepath.Join(dir, "keep.mp4")); err != nil {
		t.Fatal("library file removed")
	}
}
