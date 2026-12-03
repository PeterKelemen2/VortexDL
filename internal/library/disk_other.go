//go:build !unix

package library

func diskSpace(string) (uint64, uint64, bool) { return 0, 0, false }

func isNotDir(error) bool { return false }
