//go:build unix

package app

import "syscall"

// setUmask sets the permissions mask for files the server and yt-dlp create
// (UMASK, default 002: group-writable, so a shared media group can manage
// the downloaded files).
func setUmask(mask int) { syscall.Umask(mask) }
