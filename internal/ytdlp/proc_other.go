//go:build !linux

package ytdlp

import "os/exec"

// The container runs on Linux; elsewhere (development only) yt-dlp's own
// process is killed but its children may outlive a cancel.

func setupProcess(*exec.Cmd) {}

func killTree(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

func lowerPriority(*exec.Cmd) {}
