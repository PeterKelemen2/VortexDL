package ytdlp

import (
	"os/exec"
	"syscall"
)

// setupProcess starts yt-dlp in its own process group, so a cancel kills
// ffmpeg too, and kills it if the server dies.
func setupProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
}

// killTree kills the whole process group.
func killTree(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}

// lowerPriority renices the group, so a heavy ffmpeg merge doesn't starve
// the API.
func lowerPriority(cmd *exec.Cmd) {
	_ = syscall.Setpriority(syscall.PRIO_PGRP, cmd.Process.Pid, 10)
}
