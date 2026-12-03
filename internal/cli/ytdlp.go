package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/app"
	"github.com/PeterKelemen2/VortexDL/internal/audit"
	"github.com/PeterKelemen2/VortexDL/internal/config"
	"github.com/PeterKelemen2/VortexDL/internal/store"
	"github.com/PeterKelemen2/VortexDL/internal/ytdlp/manager"
)

const ytdlpUsage = `Usage: vortexdl ytdlp <subcommand> [flags]

Subcommands:
  status     Show the active, installed and latest versions and the update settings
  list       List the releases of a channel, newest first
  install    Download, verify and install a version (default: latest)
  use        Activate an installed version (pins it if it is older than the latest)
  check      Check GitHub for a newer version now

The commands share their state with a running server, so a version
activated here is used by the next download job without a restart.
With YTDLP_PATH set the version manager is off; only 'status' works.

Examples (Docker):
  docker exec vortex-dl vortexdl ytdlp install latest --activate
  docker exec vortex-dl vortexdl ytdlp use 2026.10.10
`

// newYtdlpManager builds the version manager from the configuration. It is
// a variable so tests can build one that trusts a fake GitHub's signing key,
// which environment variables can't carry.
var newYtdlpManager = app.NewYtdlpManager

func cmdYtdlp(ctx context.Context, args []string, env Env) error {
	if len(args) == 0 {
		return usagef("missing subcommand\n\n%s", ytdlpUsage)
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "status":
		return cmdYtdlpStatus(ctx, rest, env)
	case "list":
		return cmdYtdlpList(ctx, rest, env)
	case "install":
		return cmdYtdlpInstall(ctx, rest, env)
	case "use":
		return cmdYtdlpUse(ctx, rest, env)
	case "check":
		return cmdYtdlpCheck(ctx, rest, env)
	case "help", "-h", "--help":
		_, _ = io.WriteString(env.Stdout, ytdlpUsage)
		return nil
	}
	return usagef("unknown ytdlp subcommand %q\n\n%s", sub, ytdlpUsage)
}

// parseArgs parses flags given before or after the positional arguments
// (`install latest --activate` and `install --activate latest` both work)
// and allows at most maxArgs positional arguments.
func parseArgs(fs *flag.FlagSet, args []string, maxArgs int) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil, errHelpShown
			}
			return nil, usageError{err.Error()}
		}
		if fs.NArg() == 0 {
			break
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
	if len(pos) > maxArgs {
		return nil, usagef("unexpected argument %q", pos[maxArgs])
	}
	return pos, nil
}

func checkChannel(channel string) error {
	switch channel {
	case "", manager.ChannelStable, manager.ChannelNightly:
		return nil
	}
	return usagef("--channel must be %s or %s, got %q", manager.ChannelStable, manager.ChannelNightly, channel)
}

func isManagerCode(err error, code string) bool {
	var e *manager.Error
	return errors.As(err, &e) && e.Code == code
}

// syncWriter serialises writes: the manager reports progress and logs from
// its install goroutine.
type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

// progressPrinter is the manager's Publisher in the CLI: it prints each
// install step once, on stderr. Events can arrive out of order (Install
// publishes its first snapshot after the install goroutine has started),
// so a step is printed only if it comes after the last one printed.
type progressPrinter struct {
	mu   sync.Mutex
	w    io.Writer
	last int
}

var installSteps = map[string]int{manager.StateDownloading: 1, manager.StateVerifying: 2, manager.StateTesting: 3}

func (p *progressPrinter) PublishAdmins(name string, data any) {
	pr, ok := data.(manager.Progress)
	if name != manager.EventInstall || !ok {
		return
	}
	step := installSteps[pr.State]
	p.mu.Lock()
	defer p.mu.Unlock()
	if step <= p.last {
		return
	}
	p.last = step
	switch pr.State {
	case manager.StateDownloading:
		size := ""
		if pr.TotalBytes != nil {
			size = " (" + humanBytes(*pr.TotalBytes) + ")"
		}
		fmt.Fprintf(p.w, "Downloading yt-dlp %s%s...\n", pr.Version, size)
	case manager.StateVerifying:
		fmt.Fprintln(p.w, "Checking the download against the signed SHA2-256SUMS...")
	case manager.StateTesting:
		fmt.Fprintln(p.w, "Running `yt-dlp --version`...")
	}
}

func humanBytes(n int64) string {
	switch {
	case n < 1<<10:
		return fmt.Sprintf("%d bytes", n)
	case n < 1<<20:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
}

// ytdlpSession is an open database and the version manager built on it.
type ytdlpSession struct {
	cfg    config.Config
	st     *store.Store
	m      *manager.Manager
	stderr io.Writer // safe for the manager's goroutines
}

// openYtdlp opens the database (refusing an unmigrated one) and builds the
// manager. Only warnings from the manager are logged.
func openYtdlp(ctx context.Context, env Env) (*ytdlpSession, error) {
	cfg, st, err := openMigrated(ctx, env)
	if err != nil {
		return nil, err
	}
	stderr := &syncWriter{w: env.Stderr}
	opts := &slog.HandlerOptions{Level: max(cfg.LogLevel, slog.LevelWarn)}
	log := slog.New(slog.NewTextHandler(stderr, opts))
	// The smoke test runs yt-dlp, which needs the same TMPDIR as the server.
	app.SetupYtdlpTemp(filepath.Dir(st.Path), log, false)
	m, err := newYtdlpManager(cfg, st, &progressPrinter{w: stderr}, log)
	if err != nil {
		st.Close()
		return nil, err
	}
	return &ytdlpSession{cfg: cfg, st: st, m: m, stderr: stderr}, nil
}

// openManaged is openYtdlp for the commands that need the version manager.
func openManaged(ctx context.Context, env Env) (*ytdlpSession, error) {
	s, err := openYtdlp(ctx, env)
	if err != nil {
		return nil, err
	}
	if !s.m.Managed() {
		path := s.cfg.Downloads.YtdlpPath
		s.Close()
		return nil, fmt.Errorf("%w (YTDLP_PATH=%s): unset YTDLP_PATH to let VortexDL install and update yt-dlp", manager.ErrUnmanaged, path)
	}
	return s, nil
}

func (s *ytdlpSession) Close() { s.st.Close() }

// wait waits for a background install to finish. When ctx ends first (the
// command was interrupted), the install is abandoned with the process; its
// lock is released and its temporary folder is removed by a later cleanup.
func wait(ctx context.Context, done <-chan error) error {
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return fmt.Errorf("interrupted; the install was abandoned: %w", ctx.Err())
	}
}

// describeActive tells the user which version is active and whether it is
// pinned.
func (s *ytdlpSession) describeActive(ctx context.Context) error {
	state, err := s.m.LoadState(ctx)
	if err != nil {
		return err
	}
	if state.Pinned {
		fmt.Fprintf(s.stderr, "yt-dlp %s is active and pinned: it is older than the latest release (%s), so auto-update leaves it alone.\n",
			state.Active, state.Latest)
	} else {
		fmt.Fprintf(s.stderr, "yt-dlp %s is active (not pinned).\n", state.Active)
	}
	return nil
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func orDash(s *string) string {
	if s == nil || *s == "" {
		return "-"
	}
	return *s
}

func cmdYtdlpStatus(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("ytdlp status", "Show the yt-dlp versions and update settings. Doesn't contact GitHub.", env)
	asJSON := fs.Bool("json", false, "print the YtdlpStatus JSON")
	if err := parse(fs, args); err != nil {
		return err
	}
	s, err := openYtdlp(ctx, env)
	if err != nil {
		return err
	}
	defer s.Close()

	st, err := s.m.Status(ctx, 0)
	if err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(env.Stdout, st)
	}

	tw := tabwriter.NewWriter(env.Stdout, 0, 4, 2, ' ', 0)
	row := func(k, v string) { fmt.Fprintf(tw, "%s:\t%s\n", k, v) }
	if !st.Managed {
		row("Manager", "off (YTDLP_PATH="+s.cfg.Downloads.YtdlpPath+")")
		row("Active", orDash(st.ActiveVersion))
	} else {
		installed := strings.Join(st.InstalledVersions, ", ")
		if installed == "" {
			installed = "none"
		}
		update := "no"
		if st.UpdateAvailable {
			update = fmt.Sprintf("yes (%s → %s)", orDash(st.ActiveVersion), orDash(st.LatestVersion))
		}
		pinned := "no"
		if st.Pinned {
			pinned = "yes"
		}
		lastCheck := "never"
		if st.LastCheckedAt != nil {
			lastCheck = st.LastCheckedAt.UTC().Format(time.RFC3339)
		}
		row("Manager", "on")
		row("State", st.State)
		row("Active", orDash(st.ActiveVersion))
		row("Previous", orDash(st.PreviousVersion))
		row("Installed", installed)
		row("Latest", orDash(st.LatestVersion))
		row("Update available", update)
		row("Pinned", pinned)
		row("Channel", st.Channel)
		row("Auto-update", st.AutoUpdate)
		row("Last check", lastCheck)
	}
	if st.Error != nil {
		row("Error", st.Error.Message)
	}
	return tw.Flush()
}

func cmdYtdlpList(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("ytdlp list", "List the releases of a channel (the latest 50, newest first). Asks GitHub at most once an hour.", env)
	channel := fs.String("channel", "", "stable or nightly (default: the configured channel)")
	asJSON := fs.Bool("json", false, "print the YtdlpReleaseList JSON")
	if err := parse(fs, args); err != nil {
		return err
	}
	if err := checkChannel(*channel); err != nil {
		return err
	}
	s, err := openManaged(ctx, env)
	if err != nil {
		return err
	}
	defer s.Close()

	list, err := s.m.Releases(ctx, *channel)
	if err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(env.Stdout, list)
	}
	state, err := s.m.LoadState(ctx)
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(env.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "VERSION\tPUBLISHED\tSTATUS\tNOTES")
	for _, r := range list.Items {
		var marks []string
		if r.Active {
			marks = append(marks, "active")
			if state.Pinned {
				marks = append(marks, "pinned")
			}
		} else if r.Installed {
			marks = append(marks, "installed")
		}
		status := strings.Join(marks, ",")
		if status == "" {
			status = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", r.Version, r.PublishedAt.UTC().Format("2006-01-02"), status, r.NotesURL)
	}
	return tw.Flush()
}

func cmdYtdlpInstall(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("ytdlp install [VERSION|latest]",
		"Download, verify and install a yt-dlp version (default: latest). Prints the installed version on standard output.", env)
	activate := fs.Bool("activate", false, "make it the active version once installed")
	channel := fs.String("channel", "", "stable or nightly (default: the configured channel)")
	pos, err := parseArgs(fs, args, 1)
	if err != nil {
		return err
	}
	version := "latest"
	if len(pos) == 1 {
		version = pos[0]
	}
	if version != "latest" && !manager.ValidVersion(version) {
		return usagef("VERSION must be latest or a yt-dlp version such as 2026.11.20, got %q", version)
	}
	if err := checkChannel(*channel); err != nil {
		return err
	}
	s, err := openManaged(ctx, env)
	if err != nil {
		return err
	}
	defer s.Close()

	p, done, err := s.m.Install(ctx, manager.InstallRequest{Version: version, Channel: *channel, Activate: *activate}, audit.CLI)
	if errors.Is(err, manager.ErrVersionNotFound) {
		return fmt.Errorf("yt-dlp %s: %w (see `vortexdl ytdlp list`)", version, err)
	}
	if err != nil {
		return err
	}
	if slices.Contains(s.m.InstalledVersions(), p.Version) {
		fmt.Fprintf(s.stderr, "yt-dlp %s is already installed.\n", p.Version)
	}
	if err := wait(ctx, done); err != nil {
		return fmt.Errorf("install yt-dlp %s: %w", p.Version, err)
	}
	fmt.Fprintf(s.stderr, "Installed yt-dlp %s.\n", p.Version)
	if *activate {
		if err := s.describeActive(ctx); err != nil {
			return err
		}
	} else {
		fmt.Fprintf(s.stderr, "Run `vortexdl ytdlp use %s` to activate it.\n", p.Version)
	}
	fmt.Fprintln(env.Stdout, p.Version)
	return nil
}

func cmdYtdlpUse(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("ytdlp use VERSION|latest",
		"Activate an installed yt-dlp version. A version older than the latest is pinned; 'latest' removes the pin.", env)
	pos, err := parseArgs(fs, args, 1)
	if err != nil {
		return err
	}
	if len(pos) == 0 {
		return usagef("missing VERSION (see `vortexdl ytdlp status` for the installed versions)")
	}
	version := pos[0]
	if version != "latest" && !manager.ValidVersion(version) {
		return usagef("VERSION must be latest or a yt-dlp version such as 2026.11.20, got %q", version)
	}
	s, err := openManaged(ctx, env)
	if err != nil {
		return err
	}
	defer s.Close()

	if version == "latest" {
		state, err := s.m.LoadState(ctx)
		if err != nil {
			return err
		}
		if state.Latest == "" {
			return errors.New("the latest version isn't known yet: run `vortexdl ytdlp check` first")
		}
		version = state.Latest
	}
	err = s.m.Activate(ctx, version, audit.CLI)
	if errors.Is(err, manager.ErrNotInstalled) {
		return fmt.Errorf("yt-dlp %s: %w (install it with `vortexdl ytdlp install %s`)", version, err, version)
	}
	if err != nil {
		return err
	}
	return s.describeActive(ctx)
}

func cmdYtdlpCheck(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("ytdlp check",
		"Ask GitHub for the newest release now. With auto-update set to install, an update is installed before the command exits.", env)
	if err := parse(fs, args); err != nil {
		return err
	}
	s, err := openManaged(ctx, env)
	if err != nil {
		return err
	}
	defer s.Close()

	res, err := s.m.Check(ctx, audit.CLI)
	if err != nil {
		return err
	}
	state, err := s.m.LoadState(ctx)
	if err != nil {
		return err
	}
	latest, active := res.Latest, state.Active
	update := "no"
	if res.UpdateAvailable {
		update = fmt.Sprintf("yes (%s → %s)", active, latest)
	}
	tw := tabwriter.NewWriter(env.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintf(tw, "Latest:\t%s\n", orDash(&latest))
	fmt.Fprintf(tw, "Active:\t%s\n", orDash(&active))
	fmt.Fprintf(tw, "Update available:\t%s\n", update)
	if err := tw.Flush(); err != nil {
		return err
	}

	switch {
	case res.Installing:
		fmt.Fprintf(s.stderr, "Auto-update is set to install: installing yt-dlp %s...\n", latest)
		if err := wait(ctx, res.Done); err != nil {
			return fmt.Errorf("auto-update to yt-dlp %s: %w", latest, err)
		}
		return s.describeActive(ctx)
	case active == "":
		fmt.Fprintln(s.stderr, "No version is active. Run `vortexdl ytdlp install latest --activate` to install one.")
	case !res.UpdateAvailable:
	case state.AutoUpdate == manager.ModeInstall && state.Pinned:
		fmt.Fprintf(s.stderr, "yt-dlp %s is pinned, so auto-update leaves it alone. Run `vortexdl ytdlp install latest --activate` to update.\n", active)
	default:
		fmt.Fprintln(s.stderr, "Run `vortexdl ytdlp install latest --activate` to update.")
	}
	return nil
}
