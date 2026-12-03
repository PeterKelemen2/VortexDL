// Package app wires the server together.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/config"
	"github.com/PeterKelemen2/VortexDL/internal/httpapi"
	"github.com/PeterKelemen2/VortexDL/internal/store"
	"github.com/PeterKelemen2/VortexDL/internal/users"
	"github.com/PeterKelemen2/VortexDL/internal/version"
	"github.com/PeterKelemen2/VortexDL/web"
)

const shutdownTimeout = 15 * time.Second

// Serve runs the HTTP server until ctx is canceled, then shuts down gracefully.
func Serve(ctx context.Context, cfg config.Config, log *slog.Logger) error {
	if err := cfg.Bootstrap.Validate(); err != nil {
		return err
	}

	st, err := store.Open(ctx, cfg.DatabasePath)
	if err != nil {
		return err
	}
	defer st.Close()
	log.Info("database opened", "path", st.Path)

	if cfg.MigrateOnStart {
		applied, err := st.Migrate(ctx)
		if err != nil {
			return err
		}
		for _, m := range applied {
			log.Info("migration applied", "version", m.Version, "name", m.Name, "duration_ms", m.Duration.Milliseconds())
		}
	} else if pending, err := st.HasPendingMigrations(ctx); err != nil {
		return err
	} else if pending {
		return errors.New("the database has pending migrations and MIGRATE_ON_START=false; run `vortexdl migrate` first")
	}

	if cfg.Bootstrap.Enabled() {
		if err := bootstrapAdmin(ctx, users.NewService(st), cfg.Bootstrap, log); err != nil {
			return err
		}
	}

	ln, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.ListenAddr, err)
	}
	srv := &http.Server{
		Handler: httpapi.New(httpapi.Deps{
			DB:      st,
			Log:     log,
			Version: version.Version,
			Static:  web.Dist(),
		}),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
		// No ReadTimeout/WriteTimeout: SSE streams and large file downloads
		// set their own deadlines through http.ResponseController.
	}

	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	log.Info("listening", "addr", ln.Addr().String(), "version", version.Version)

	select {
	case err := <-errc:
		return fmt.Errorf("http server: %w", err)
	case <-ctx.Done():
	}

	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	if err := <-errc; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	log.Info("stopped")
	return nil
}

func bootstrapAdmin(ctx context.Context, svc *users.Service, b config.BootstrapAdmin, log *slog.Logger) error {
	res, err := svc.BootstrapAdmin(ctx, b.Username, b.Email, b.Password)
	if err != nil {
		return fmt.Errorf("create initial admin from INITIAL_ADMIN_*: %w", err)
	}
	switch res {
	case users.BootstrapCreated:
		log.Info("initial admin created", "username", b.Username)
	case users.BootstrapSkippedAdminExists:
		log.Debug("initial admin not created: an admin already exists")
	case users.BootstrapSkippedUsernameTaken:
		log.Warn("initial admin not created: the username exists as a regular user; promote it with `vortexdl user set-role`",
			"username", b.Username)
	}
	return nil
}
