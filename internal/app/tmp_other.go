//go:build !linux

package app

import "os"

func noexec(string) bool { return false }

func ownedByMe(os.FileInfo) bool { return true }
