package ytdlp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/PeterKelemen2/VortexDL/internal/reaper"
)

// ErrUnavailable means no usable yt-dlp binary was found.
var ErrUnavailable = errors.New("yt-dlp is not available")

// Binary is a yt-dlp executable and its version.
type Binary struct {
	Path    string
	Version string
}

// Locator finds the yt-dlp binary a job should use. Each job asks when it
// starts, so a new version is picked up without a restart.
type Locator interface {
	Locate(ctx context.Context) (Binary, error)
}

// StaticLocator uses a fixed path (YTDLP_PATH), or yt-dlp from PATH when
// Path is empty. The version manager (phase 4b) replaces it by default.
type StaticLocator struct {
	Path string

	mu     sync.Mutex
	cached Binary
	key    string
}

// Locate implements Locator. The version is cached until the file changes.
func (l *StaticLocator) Locate(ctx context.Context) (Binary, error) {
	path := l.Path
	if path == "" {
		p, err := exec.LookPath("yt-dlp")
		if err != nil {
			return Binary{}, fmt.Errorf("%w: yt-dlp is not on PATH; set YTDLP_PATH", ErrUnavailable)
		}
		path = p
	}
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() {
		return Binary{}, fmt.Errorf("%w: %s not found", ErrUnavailable, path)
	}
	key := fmt.Sprintf("%s|%d|%d", path, fi.Size(), fi.ModTime().UnixNano())
	l.mu.Lock()
	defer l.mu.Unlock()
	if key == l.key {
		return l.cached, nil
	}
	v, err := Version(ctx, path)
	if err != nil {
		return Binary{}, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	l.cached, l.key = Binary{Path: path, Version: v}, key
	return l.cached, nil
}

// Version runs `yt-dlp --version`.
func Version(ctx context.Context, path string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tmp, cleanTmp, err := runTempDir()
	if err != nil {
		return "", err
	}
	defer cleanTmp()
	cmd := exec.CommandContext(ctx, path, "--version")
	cmd.Env = withTempDir(Env(os.TempDir()), tmp)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := reaper.Run(cmd); err != nil {
		return "", fmt.Errorf("%s --version: %w", path, err)
	}
	v := strings.TrimSpace(out.String())
	if v == "" || len(v) > 64 || strings.IndexFunc(v, func(r rune) bool { return !unicode.IsPrint(r) || unicode.IsSpace(r) }) >= 0 {
		return "", fmt.Errorf("%s --version printed %q, not a version", path, v)
	}
	return v, nil
}

// Readier is implemented by locators that may not have a binary yet (the
// version manager on first run). Workers don't take jobs while Ready is
// false.
type Readier interface {
	Ready(ctx context.Context) bool
}
