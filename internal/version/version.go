// Package version holds the build version.
package version

// Version is set at build time:
//
//	go build -ldflags "-X github.com/PeterKelemen2/VortexDL/internal/version.Version=$(cat VERSION)"
var Version = "dev"
