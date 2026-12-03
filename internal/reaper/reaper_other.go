//go:build !linux

package reaper

import (
	"context"
	"log/slog"
)

// Enable does nothing outside Linux (the container runs on Linux).
func Enable(context.Context, *slog.Logger) bool { return false }
