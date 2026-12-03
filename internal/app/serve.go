// Package app wires the server together.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/auth"
	"github.com/PeterKelemen2/VortexDL/internal/avatars"
	"github.com/PeterKelemen2/VortexDL/internal/config"
	"github.com/PeterKelemen2/VortexDL/internal/egress"
	"github.com/PeterKelemen2/VortexDL/internal/events"
	"github.com/PeterKelemen2/VortexDL/internal/httpapi"
	"github.com/PeterKelemen2/VortexDL/internal/jobs"
	"github.com/PeterKelemen2/VortexDL/internal/library"
	"github.com/PeterKelemen2/VortexDL/internal/mail"
	"github.com/PeterKelemen2/VortexDL/internal/reaper"
	"github.com/PeterKelemen2/VortexDL/internal/store"
	"github.com/PeterKelemen2/VortexDL/internal/users"
	"github.com/PeterKelemen2/VortexDL/internal/version"
	"github.com/PeterKelemen2/VortexDL/internal/ytdlp"
	"github.com/PeterKelemen2/VortexDL/web"
)

const shutdownTimeout = 15 * time.Second

// Serve runs the HTTP server until ctx is canceled, then shuts down gracefully.
func Serve(ctx context.Context, cfg config.Config, log *slog.Logger) error {
	if err := cfg.Bootstrap.Validate(); err != nil {
		return err
	}

	setUmask(cfg.Downloads.Umask)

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

	svc := users.NewService(st)
	if cfg.Bootstrap.Enabled() {
		if err := bootstrapAdmin(ctx, svc, cfg.Bootstrap, log); err != nil {
			return err
		}
	}

	sessions := auth.NewSessions(st, cfg.SessionIdleTimeout, cfg.SessionMaxLifetime, cfg.CookieSecure, log)
	rl := cfg.RateLimits
	limits := httpapi.Limits{
		Login:             auth.NewLimiter(rl.Login.Count, rl.Login.Per, rl.Enabled),
		Register:          auth.NewLimiter(rl.Register.Count, rl.Register.Per, rl.Enabled),
		PasswordReset:     auth.NewLimiter(rl.PasswordReset.Count, rl.PasswordReset.Per, rl.Enabled),
		EmailVerification: auth.NewLimiter(rl.EmailVerification.Count, rl.EmailVerification.Per, rl.Enabled),
		PerAddress:        auth.NewLimiter(1, 2*time.Minute, rl.Enabled),
		Accounts:          auth.NewBackoff(),
		Download:          auth.NewLimiter(rl.Download.Count, rl.Download.Per, rl.Enabled),
	}
	var mailer *mail.Mailer
	if cfg.SMTP.Enabled() {
		mailer = mail.NewMailer(mail.NewSMTPSender(cfg.SMTP), log)
		log.Info("email enabled", "smtp_host", cfg.SMTP.Host, "security", cfg.SMTP.Security)
	} else {
		log.Info("email disabled (SMTP_HOST not set): no verification or password-reset emails")
	}
	if len(cfg.TrustedProxies) == 0 {
		log.Info("no TRUSTED_PROXIES: client IPs are the connection peers and X-Forwarded-* headers are ignored")
	}

	reaperCtx, stopReaper := context.WithCancel(context.Background())
	defer stopReaper()
	if reaper.Enable(reaperCtx, log) {
		log.Debug("child subreaper enabled")
	}
	SetupYtdlpTemp(filepath.Dir(st.Path), log, true)

	hub := events.NewHub()
	ytdlpMgr, err := NewYtdlpManager(cfg, st, hub, log)
	if err != nil {
		return err
	}
	jobSvc, closeJobs, err := startJobs(ctx, st, cfg.Downloads, hub, ytdlpMgr, log)
	if err != nil {
		return err
	}
	defer closeJobs()
	ytdlpMgr.OnReady(jobSvc.WakeAll)
	mgrCtx, stopMgr := context.WithCancel(context.Background())
	defer func() {
		stopMgr()
		waitCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := ytdlpMgr.Wait(waitCtx); err != nil {
			log.Warn("shutdown: the yt-dlp manager did not stop in time", "err", err)
		}
	}()
	ytdlpMgr.Start(mgrCtx)

	janitorCtx, stopJanitor := context.WithCancel(context.Background())
	defer stopJanitor()
	go janitor(janitorCtx, sessions, limits, log)

	// Profile images from the Python version are re-encoded once, in the
	// background; until then those users show no avatar.
	avatarSvc := avatars.New(cfg.Avatars, st, log)
	importCtx, stopImport := context.WithCancel(context.Background())
	importDone := make(chan struct{})
	go func() {
		defer close(importDone)
		if err := avatarSvc.ImportLegacy(importCtx); err != nil && importCtx.Err() == nil {
			log.Error("importing profile images from the Python version failed", "err", err)
		}
	}()
	defer func() { stopImport(); <-importDone }()

	ln, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.ListenAddr, err)
	}
	srv := &http.Server{
		Handler: httpapi.New(httpapi.Deps{
			DB:       st,
			Log:      log,
			Version:  version.Version,
			Static:   web.Dist(),
			Users:    svc,
			Sessions: sessions,
			Proxies:  auth.ProxyResolver{Trusted: cfg.TrustedProxies},
			Mailer:   mailer,
			Limits:   limits,
			Auth: httpapi.AuthSettings{
				AppName:                  "VortexDL",
				RegistrationMode:         cfg.RegistrationMode,
				PublicURL:                cfg.PublicURL,
				RequireEmailVerification: cfg.RequireEmailVerification,
				EmailVerificationTTL:     cfg.EmailVerificationTTL,
				PasswordResetTTL:         cfg.PasswordResetTTL,
				CookieSecure:             cfg.CookieSecure,
			},
			Jobs:    jobSvc,
			Hub:     hub,
			Ytdlp:   ytdlpMgr,
			Avatars: avatarSvc,
			Config:  cfg,
		}),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
		// No ReadTimeout/WriteTimeout: SSE streams and large file downloads
		// set their own deadlines through http.ResponseController.
	}

	// Open event streams end first, or Shutdown would wait for them.
	srv.RegisterOnShutdown(hub.Close)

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
	if err := jobSvc.Stop(shutdownCtx); err != nil {
		log.Warn("shutdown: workers did not stop in time", "err", err)
	}
	if mailer != nil {
		if err := mailer.Wait(shutdownCtx); err != nil {
			log.Warn("shutdown: some emails may not have been sent", "err", err)
		}
	}
	log.Info("stopped")
	return nil
}

func bootstrapAdmin(ctx context.Context, svc *users.Service, b config.BootstrapAdmin, log *slog.Logger) error {
	if b.PasswordFileMissing {
		admins, err := store.CountAdmins(ctx, svc.Store().R, 0)
		if err != nil {
			return err
		}
		if admins == 0 {
			return errors.New("INITIAL_ADMIN_PASSWORD_FILE names a file that doesn't exist, and there is no admin yet to skip the bootstrap")
		}
		log.Debug("initial admin not created: an admin exists (INITIAL_ADMIN_PASSWORD_FILE is gone and no longer needed)")
		return nil
	}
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

// startJobs starts the egress proxy and the job workers. The returned
// function stops both.
func startJobs(ctx context.Context, st *store.Store, cfg config.Downloads, hub *events.Hub, locator ytdlp.Locator, log *slog.Logger) (*jobs.Service, func(), error) {
	proxy, err := egress.New(cfg.AllowPrivateTargets, log)
	if err != nil {
		return nil, nil, err
	}
	if cfg.AllowPrivateTargets {
		log.Warn("ALLOW_PRIVATE_DOWNLOAD_TARGETS=true: downloads may reach this server and the local network")
	}
	lib, err := openLibrary(cfg, log)
	if err != nil {
		proxy.Close()
		return nil, nil, err
	}
	if bin, err := locator.Locate(ctx); err != nil {
		if cfg.YtdlpPath != "" {
			log.Warn("yt-dlp not found at YTDLP_PATH: downloads will fail until it is there", "err", err)
		} else {
			log.Info("no yt-dlp version installed yet: jobs wait until the first-run install finishes")
		}
	} else {
		log.Info("yt-dlp ready", "path", bin.Path, "version", bin.Version)
	}
	svc := jobs.New(st, cfg, hub, locator, proxy, lib, log)
	if err := svc.Start(ctx); err != nil {
		proxy.Close()
		return nil, nil, err
	}
	log.Info("job workers started", "workers", cfg.Workers, "device_download_dir", cfg.DeviceDir)
	return svc, func() {
		ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		_ = svc.Stop(ctx) // a no-op after a normal shutdown
		proxy.Close()
	}, nil
}

// openLibrary checks the host destinations. Destinations set in
// DESTINATIONS must all be usable, or the server doesn't start. The default
// (Downloads=/downloads) is used only if that folder exists.
func openLibrary(cfg config.Downloads, log *slog.Logger) (*library.Library, error) {
	dests := cfg.Destinations
	if !cfg.DestinationsSet {
		if fi, err := os.Stat(dests[0].Path); err != nil || !fi.IsDir() {
			log.Info("no host destinations: DESTINATIONS is not set and " + dests[0].Path + " doesn't exist; admins can only download to their device")
			return nil, nil
		}
	}
	lib := library.New(dests, cfg.BrowseMaxEntries, cfg.FilenameMode == config.FilenameWindows)
	if err := lib.Check(); err != nil {
		return nil, fmt.Errorf("host destinations: %w (mount the folders and make them writable for this user, uid %d)", err, os.Getuid())
	}
	for _, d := range dests {
		log.Info("host destination ready", "name", d.Name, "path", d.Path)
	}
	return lib, nil
}

// janitor runs hourly housekeeping: deleting expired sessions and dropping
// idle rate-limiter state.
func janitor(ctx context.Context, sessions *auth.Sessions, limits httpapi.Limits, log *slog.Logger) {
	run := func() {
		if n, err := sessions.Cleanup(ctx); err != nil {
			if ctx.Err() == nil {
				log.Warn("session cleanup failed", "err", err)
			}
		} else if n > 0 {
			log.Info("expired sessions deleted", "count", n)
		}
		for _, l := range []*auth.Limiter{limits.Login, limits.Register, limits.PasswordReset, limits.EmailVerification, limits.PerAddress, limits.Download} {
			l.Prune()
		}
		limits.Accounts.Prune()
	}
	run()
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			run()
		}
	}
}
