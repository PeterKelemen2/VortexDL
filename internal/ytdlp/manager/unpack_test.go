package manager

import (
	"archive/zip"
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/PeterKelemen2/VortexDL/internal/ytdlp/manager/managertest"
)

// archiveEnv uses the one-folder build, as the manager does by default.
func archiveEnv(c *Config) { c.Asset = managertest.ArchiveAsset }

// The one-folder build installs as YTDLP_DIR/<version>/yt-dlp with its
// _internal folder next to it (the fake program exits without it), and
// only the program and the files the archive marks so are executable.
func TestInstallArchive(t *testing.T) {
	e := newEnv(t, archiveEnv)
	e.add(current)
	e.mustInstall(current, true)
	dir := filepath.Join(e.cfg.Dir, current)
	b, err := e.m.Locate(e.ctx)
	if err != nil || b.Path != filepath.Join(dir, binaryName) || b.Version != current {
		t.Fatalf("Locate = %+v, %v", b, err)
	}
	modes := map[string]fs.FileMode{
		binaryName:                      0o755,
		"_internal/base_library.zip":    0o644,
		"_internal/lib-dynload/_ssl.so": 0o755,
	}
	for name, want := range modes {
		fi, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if got := fi.Mode().Perm() &^ 0o022; got != want&^0o022 {
			t.Errorf("%s mode = %v, want %v", name, got, want)
		}
	}
	for _, gone := range []string{".download", "yt-dlp_linux"} {
		if _, err := os.Lstat(filepath.Join(dir, gone)); !os.IsNotExist(err) {
			t.Errorf("%s left in the version folder (%v)", gone, err)
		}
	}
}

// Without YTDLP_ASSET, amd64 gets the one-folder build.
func TestInstallDefaultAssetIsArchive(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.Asset, c.Arch = "", "amd64" })
	e.gh.Add(ChannelStable, managertest.Release{Version: current, AssetName: managertest.ArchiveAsset})
	e.mustInstall(current, true)
	if _, err := os.Stat(filepath.Join(e.cfg.Dir, current, "_internal")); err != nil {
		t.Fatal(err)
	}
}

type zipEntry struct {
	name string
	mode fs.FileMode
	data string
}

func zipOf(t *testing.T, entries ...zipEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, en := range entries {
		h := &zip.FileHeader{Name: en.name, Method: zip.Deflate}
		h.SetMode(en.mode)
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(en.data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// A signed archive that is malformed or tries to write outside its folder
// is refused, and nothing of it stays behind.
func TestInstallRejectsBadArchive(t *testing.T) {
	prog := zipEntry{"yt-dlp_linux", 0o755, string(managertest.FakeBinary(newer))}
	lib := zipEntry{"_internal/base_library.zip", 0o644, "python"}
	cases := map[string][]byte{
		"parent path":   zipOf(t, prog, lib, zipEntry{"../escaped", 0o644, "x"}),
		"nested parent": zipOf(t, prog, lib, zipEntry{"_internal/../../escaped", 0o644, "x"}),
		"absolute path": zipOf(t, prog, lib, zipEntry{"/tmp/escaped", 0o644, "x"}),
		"backslash":     zipOf(t, prog, lib, zipEntry{`..\escaped`, 0o644, "x"}),
		"symlink":       zipOf(t, prog, zipEntry{"_internal", fs.ModeSymlink | 0o777, "../.."}),
		"device":        zipOf(t, prog, lib, zipEntry{"_internal/dev", fs.ModeDevice | 0o644, ""}),
		"duplicate":     zipOf(t, prog, lib, lib),
		"no program":    zipOf(t, lib),
		"program dir":   zipOf(t, lib, zipEntry{"yt-dlp_linux/", fs.ModeDir | 0o755, ""}),
		"not a zip":     managertest.FakeBinary(newer),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			e := withActive(t, archiveEnv)
			e.gh.Add(ChannelStable, managertest.Release{Version: newer, AssetName: managertest.ArchiveAsset, Binary: data})
			err := e.install(newer, true)
			e.assertRejected(err, newer, "smoke_test_failed")
			e.assertStillCurrent()
			if _, err := os.Lstat(filepath.Join(e.cfg.Dir, "escaped")); !os.IsNotExist(err) {
				t.Errorf("an entry escaped the install folder (%v)", err)
			}
		})
	}
}

// The size cap counts the bytes really written, not the archive's claims.
func TestUnpackSizeCap(t *testing.T) {
	src := filepath.Join(t.TempDir(), "a.zip")
	if err := os.WriteFile(src, zipOf(t, zipEntry{"big", 0o644, string(make([]byte, 4096))}), 0o600); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.OpenReader(src)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if _, err := writeEntry(root, "big", 0o644, zr.File[0], 4095); err == nil {
		t.Fatal("4096 bytes passed a 4095-byte budget")
	}
	if n, err := writeEntry(root, "big2", 0o644, zr.File[0], 4096); err != nil || n != 4096 {
		t.Fatalf("writeEntry = %d, %v", n, err)
	}
}
