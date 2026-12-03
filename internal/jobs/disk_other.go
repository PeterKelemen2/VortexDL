//go:build !unix

package jobs

func freeBytes(string) (uint64, bool) { return 0, false }
