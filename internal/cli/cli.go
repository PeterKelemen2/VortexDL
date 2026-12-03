// Package cli implements the vortexdl command line.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"golang.org/x/term"

	"github.com/PeterKelemen2/VortexDL/internal/app"
	"github.com/PeterKelemen2/VortexDL/internal/config"
	"github.com/PeterKelemen2/VortexDL/internal/password"
	"github.com/PeterKelemen2/VortexDL/internal/store"
	"github.com/PeterKelemen2/VortexDL/internal/users"
	"github.com/PeterKelemen2/VortexDL/internal/version"
	"github.com/PeterKelemen2/VortexDL/internal/ytdlp/manager"
)

// Exit codes. They are part of the CLI's interface: scripts may depend on them.
const (
	ExitOK       = 0
	ExitError    = 1
	ExitNotFound = 2  // the named user, release or installed version doesn't exist
	ExitPolicy   = 3  // the password breaks the policy
	ExitBusy     = 4  // the database stayed locked, or another yt-dlp install is running
	ExitRefused  = 5  // a safety rule refused the change (last admin; yt-dlp manager off)
	ExitUsage    = 64 // wrong arguments (EX_USAGE)
)

// Env is the outside world the CLI talks to. Tests replace it.
type Env struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	Getenv func(string) string
	// StdinIsTerminal reports whether passwords can be prompted for.
	StdinIsTerminal func() bool
	// ReadSecret prompts on the terminal and reads a line without echo.
	ReadSecret func(prompt string) (string, error)
}

// OSEnv returns an Env for the real process.
func OSEnv() Env {
	fd := int(os.Stdin.Fd())
	return Env{
		Stdin:           os.Stdin,
		Stdout:          os.Stdout,
		Stderr:          os.Stderr,
		Getenv:          os.Getenv,
		StdinIsTerminal: func() bool { return term.IsTerminal(fd) },
		ReadSecret: func(prompt string) (string, error) {
			fmt.Fprint(os.Stderr, prompt)
			b, err := term.ReadPassword(fd)
			fmt.Fprintln(os.Stderr)
			return string(b), err
		},
	}
}

type usageError struct{ msg string }

func (e usageError) Error() string { return e.msg }

func usagef(format string, a ...any) error { return usageError{fmt.Sprintf(format, a...)} }

const topUsage = `Usage: vortexdl <command> [flags]

Commands:
  serve          Run the web server (default in the Docker image)
  migrate        Apply database migrations (--status to list them)
  user           Manage accounts: create, set-password, set-role, revoke-sessions, list
  ytdlp          Manage yt-dlp versions: status, list, install, use, check
  healthcheck    Exit 0 if the local server answers /health (used by Docker)
  version        Print the version

Run 'vortexdl <command> -h' for the flags of a command.
`

// Run executes the command line in args (without the program name) and
// returns the process exit code.
func Run(ctx context.Context, args []string, env Env) int {
	if len(args) == 0 {
		fmt.Fprint(env.Stderr, topUsage)
		return ExitUsage
	}
	var err error
	switch cmd, rest := args[0], args[1:]; cmd {
	case "serve":
		err = cmdServe(ctx, rest, env)
	case "migrate":
		err = cmdMigrate(ctx, rest, env)
	case "user":
		err = cmdUser(ctx, rest, env)
	case "ytdlp":
		err = cmdYtdlp(ctx, rest, env)
	case "healthcheck":
		err = cmdHealthcheck(ctx, rest, env)
	case "version", "--version":
		fmt.Fprintln(env.Stdout, version.Version)
	case "help", "-h", "--help":
		fmt.Fprint(env.Stdout, topUsage)
	default:
		err = usagef("unknown command %q\n\n%s", cmd, topUsage)
	}
	return report(err, env)
}

// report prints err and maps it to an exit code.
func report(err error, env Env) int {
	if err == nil {
		return ExitOK
	}
	var ue usageError
	var pe *password.PolicyError
	code := ExitError
	switch {
	case errors.As(err, &ue):
		code = ExitUsage
	case errors.Is(err, errHelpShown):
		return ExitOK
	case errors.Is(err, users.ErrNotFound),
		errors.Is(err, manager.ErrVersionNotFound),
		errors.Is(err, manager.ErrNotInstalled):
		code = ExitNotFound
	case errors.Is(err, manager.ErrInstallInProgress), isManagerCode(err, "install_in_progress"):
		code = ExitBusy
	case errors.Is(err, manager.ErrUnmanaged):
		code = ExitRefused
	case errors.Is(err, manager.ErrInvalid):
		code = ExitUsage
	case errors.As(err, &pe):
		code = ExitPolicy
	case errors.Is(err, users.ErrLastAdmin):
		code = ExitRefused
	case store.IsBusy(err):
		code = ExitBusy
		err = fmt.Errorf("the database is locked by another process (waited %d ms): %w", store.BusyTimeoutMillis, err)
	}
	fmt.Fprintln(env.Stderr, "error:", err)
	return code
}

func loadConfig(env Env) (config.Config, error) {
	cfg, err := config.Load(env.Getenv)
	if err != nil {
		return cfg, fmt.Errorf("configuration: %w", err)
	}
	return cfg, nil
}

func newLogger(cfg config.Config, w io.Writer) *slog.Logger {
	opts := &slog.HandlerOptions{Level: cfg.LogLevel}
	if cfg.LogFormat == "text" {
		return slog.New(slog.NewTextHandler(w, opts))
	}
	return slog.New(slog.NewJSONHandler(w, opts))
}

func cmdServe(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("serve", "Run the web server.", env)
	if err := parse(fs, args); err != nil {
		return err
	}
	cfg, err := loadConfig(env)
	if err != nil {
		return err
	}
	log := newLogger(cfg, env.Stderr)
	for _, w := range cfg.Warnings {
		log.Warn(w)
	}
	return app.Serve(ctx, cfg, log)
}

func cmdMigrate(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("migrate", "Apply pending database migrations.", env)
	status := fs.Bool("status", false, "list migrations and whether they are applied, without changing anything")
	if err := parse(fs, args); err != nil {
		return err
	}
	cfg, err := loadConfig(env)
	if err != nil {
		return err
	}
	st, err := store.Open(ctx, cfg.DatabasePath)
	if err != nil {
		return err
	}
	defer st.Close()

	if *status {
		states, err := st.MigrationStatus(ctx)
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(env.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "VERSION\tNAME\tSTATE\tAPPLIED AT")
		for _, m := range states {
			state, at := "pending", ""
			if m.Applied {
				state, at = "applied", m.AppliedAt.UTC().Format(time.RFC3339)
			}
			fmt.Fprintf(tw, "%d\t%s\t%s\t%s\n", m.Version, m.Name, state, at)
		}
		return tw.Flush()
	}

	applied, err := st.Migrate(ctx)
	if err != nil {
		return err
	}
	if len(applied) == 0 {
		fmt.Fprintln(env.Stderr, "Database is up to date.")
		return nil
	}
	for _, m := range applied {
		fmt.Fprintf(env.Stderr, "Applied %s (%d ms)\n", m.Name, m.Duration.Milliseconds())
	}
	return nil
}

func cmdHealthcheck(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("healthcheck", "Check that the local server answers /health.", env)
	timeout := fs.Duration("timeout", 3*time.Second, "how long to wait for an answer")
	if err := parse(fs, args); err != nil {
		return err
	}
	cfg, err := loadConfig(env)
	if err != nil {
		return err
	}
	url, err := healthURL(cfg.ListenAddr)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("health check: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("health check: %s answered %s", url, resp.Status)
	}
	return nil
}

// healthURL turns LISTEN_ADDR into a URL on the loopback interface.
func healthURL(listenAddr string) (string, error) {
	host, port, err := net.SplitHostPort(listenAddr)
	if err != nil {
		return "", fmt.Errorf("LISTEN_ADDR %q: %w", listenAddr, err)
	}
	switch host {
	case "", "0.0.0.0", "::", "[::]":
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(strings.Trim(host, "[]"), port) + "/health", nil
}
