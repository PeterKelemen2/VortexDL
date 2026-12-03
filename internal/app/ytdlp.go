package app

import (
	"log/slog"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/config"
	"github.com/PeterKelemen2/VortexDL/internal/store"
	"github.com/PeterKelemen2/VortexDL/internal/ytdlp/manager"
)

// checkJitter spreads the nightly checks of many installs over 15 minutes.
const checkJitter = 15 * time.Minute

// NewYtdlpManager returns the yt-dlp version manager, or an unmanaged one
// that only reports on YTDLP_PATH when that is set. pub may be nil (CLI).
func NewYtdlpManager(cfg config.Config, st *store.Store, pub manager.Publisher, log *slog.Logger) (*manager.Manager, error) {
	if cfg.Downloads.YtdlpPath != "" {
		return manager.NewUnmanaged(cfg.Downloads.YtdlpPath), nil
	}
	y := cfg.Ytdlp
	return manager.New(manager.Config{
		Dir:         y.Dir,
		ReleasesURL: y.ReleasesURL,
		MaxBytes:    y.MaxBytes,
		Asset:       y.Asset,
		CheckTime:   y.CheckTime,
		CheckJitter: checkJitter,
		GitHubToken: y.GitHubToken,
	}, st, pub, log)
}
