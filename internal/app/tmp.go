package app

import (
	"crypto/sha256"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/PeterKelemen2/VortexDL/internal/ytdlp"
)

// SetupYtdlpTemp picks yt-dlp's TMPDIR (plan §7, "/tmp and yt-dlp"). The
// default one-folder build only keeps temporary files there, but a one-file
// build (YTDLP_ASSET, or YTDLP_PATH) unpacks into TMPDIR at every start and
// runs code from there. Docker mounts a tmpfs /tmp noexec, and a
// read-only root filesystem without a tmpfs has no writable /tmp at all,
// so in both cases <data dir>/tmp is used instead.
//
// The folder under TMPDIR is per instance (user and data folder), so two
// installs on one host don't clean up each other's runs. Only the server
// passes clean: a `vortexdl ytdlp` command runs next to a live server and
// must not remove the folders of its running jobs.
func SetupYtdlpTemp(dataDir string, log *slog.Logger, clean bool) {
	sum := sha256.Sum256([]byte(dataDir))
	root := filepath.Join(os.TempDir(), fmt.Sprintf("vortexdl-%d-%x", os.Getuid(), sum[:4]))
	if problem := tempProblem(root); problem != "" {
		dir := filepath.Join(dataDir, "tmp")
		if p := tempProblem(dir); p != "" {
			log.Warn("yt-dlp has no usable folder to unpack itself in, so it may fail to start. Set TMPDIR to a writable folder that allows running programs",
				"tmpdir", root, "tmpdir_problem", problem, "data_tmp", dir, "data_tmp_problem", p)
			return
		}
		log.Info("TMPDIR can't be used for yt-dlp; its temporary folder goes on the data volume instead",
			"tmpdir", root, "problem", problem, "dir", dir)
		root = dir
	}
	if clean {
		ytdlp.CleanTempRoot(root)
	}
	ytdlp.SetTempRoot(root)
}

// tempProblem creates dir if needed and says why yt-dlp can't use it, or ""
// when it can.
func tempProblem(dir string) string {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "can't be created: " + err.Error()
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return err.Error()
	}
	// Under a shared /tmp another user could have created the folder (or a
	// link) first.
	if !fi.IsDir() || !ownedByMe(fi) {
		return "is not a folder owned by this user"
	}
	if noexec(dir) {
		return "is on a filesystem mounted noexec"
	}
	probe, err := os.MkdirTemp(dir, ".probe-")
	if err != nil {
		return "is not writable: " + err.Error()
	}
	_ = os.Remove(probe)
	return ""
}
