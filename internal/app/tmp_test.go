package app

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PeterKelemen2/VortexDL/internal/ytdlp"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func TestSetupYtdlpTemp(t *testing.T) {
	t.Cleanup(func() { ytdlp.SetTempRoot("") })

	t.Run("per-instance folder under TMPDIR", func(t *testing.T) {
		tmp, data := t.TempDir(), t.TempDir()
		t.Setenv("TMPDIR", tmp)
		SetupYtdlpTemp(data, quiet, false)
		root := ytdlp.TempRoot()
		if filepath.Dir(root) != tmp || !strings.HasPrefix(filepath.Base(root), "vortexdl-") {
			t.Fatalf("root = %q, want a vortexdl-* folder in %s", root, tmp)
		}
		if fi, err := os.Stat(root); err != nil || fi.Mode().Perm() != 0o700 {
			t.Fatalf("root: %v %v, want a 0700 folder", fi, err)
		}

		// Another data folder gets another root.
		SetupYtdlpTemp(t.TempDir(), quiet, false)
		if other := ytdlp.TempRoot(); other == root {
			t.Fatalf("two data folders share the temp root %s", root)
		}

		// Leftover runs are removed only when clean is set (the server), not
		// by a CLI command running next to it.
		left := filepath.Join(root, "vortexdl-ytdlp-123")
		if err := os.Mkdir(left, 0o700); err != nil {
			t.Fatal(err)
		}
		SetupYtdlpTemp(data, quiet, false)
		if _, err := os.Stat(left); err != nil {
			t.Fatalf("a CLI setup removed a run folder: %v", err)
		}
		SetupYtdlpTemp(data, quiet, true)
		if _, err := os.Stat(left); !os.IsNotExist(err) {
			t.Fatalf("server setup kept a leftover run folder: %v", err)
		}
	})

	t.Run("unwritable TMPDIR falls back to the data volume", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("root can write to a read-only folder")
		}
		tmp, data := t.TempDir(), t.TempDir()
		if err := os.Chmod(tmp, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(tmp, 0o700) })
		t.Setenv("TMPDIR", tmp)
		SetupYtdlpTemp(data, quiet, true)
		if got, want := ytdlp.TempRoot(), filepath.Join(data, "tmp"); got != want {
			t.Fatalf("root = %q, want %q", got, want)
		}
	})

	t.Run("existing folder that can't be written falls back", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("root can write to a read-only folder")
		}
		tmp, data := t.TempDir(), t.TempDir()
		t.Setenv("TMPDIR", tmp)
		SetupYtdlpTemp(data, quiet, false)
		root := ytdlp.TempRoot()
		if err := os.Chmod(root, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(root, 0o700) })
		SetupYtdlpTemp(data, quiet, false)
		if got, want := ytdlp.TempRoot(), filepath.Join(data, "tmp"); got != want {
			t.Fatalf("root = %q, want %q", got, want)
		}
	})

	t.Run("a link planted at the folder's path is not used", func(t *testing.T) {
		tmp, data, elsewhere := t.TempDir(), t.TempDir(), t.TempDir()
		t.Setenv("TMPDIR", tmp)
		SetupYtdlpTemp(data, quiet, false)
		root := ytdlp.TempRoot()
		if err := os.Remove(root); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(elsewhere, root); err != nil {
			t.Fatal(err)
		}
		SetupYtdlpTemp(data, quiet, false)
		if got, want := ytdlp.TempRoot(), filepath.Join(data, "tmp"); got != want {
			t.Fatalf("root = %q, want the data volume %q", got, want)
		}
	})
}
