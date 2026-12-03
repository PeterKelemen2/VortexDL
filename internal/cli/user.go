package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/audit"
	"github.com/PeterKelemen2/VortexDL/internal/config"
	"github.com/PeterKelemen2/VortexDL/internal/password"
	"github.com/PeterKelemen2/VortexDL/internal/store"
	"github.com/PeterKelemen2/VortexDL/internal/users"
)

const userUsage = `Usage: vortexdl user <subcommand> [flags]

Subcommands:
  create            Create an account
  set-password      Set or generate a password (signs the user out everywhere)
  set-role          Make a user admin or regular user
  revoke-sessions   Sign a user out everywhere
  list              List accounts

Passwords are never accepted as flag values (they would show up in 'ps' and
shell history). Give them with --password-stdin, --generate, or at the
interactive prompt.

Examples (Docker):
  docker exec -it vortex-dl vortexdl user set-password --username admin
  printf '%s' "$PW" | docker exec -i vortex-dl vortexdl user set-password --username admin --password-stdin
  docker exec vortex-dl vortexdl user create --username alice --role user --generate
`

// maxPasswordInput bounds --password-stdin reads. It is far above
// password.MaxLength, so the policy check reports an over-long password.
const maxPasswordInput = 4096

func cmdUser(ctx context.Context, args []string, env Env) error {
	if len(args) == 0 {
		return usagef("missing subcommand\n\n%s", userUsage)
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "create":
		return cmdUserCreate(ctx, rest, env)
	case "set-password":
		return cmdUserSetPassword(ctx, rest, env)
	case "set-role":
		return cmdUserSetRole(ctx, rest, env)
	case "revoke-sessions":
		return cmdUserRevokeSessions(ctx, rest, env)
	case "list":
		return cmdUserList(ctx, rest, env)
	case "help", "-h", "--help":
		_, _ = io.WriteString(env.Stdout, userUsage)
		return nil
	}
	return usagef("unknown user subcommand %q\n\n%s", sub, userUsage)
}

var errHelpShown = errors.New("help shown")

func newFlagSet(name, summary string, env Env) *flag.FlagSet {
	fs := flag.NewFlagSet("vortexdl "+name, flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	fs.Usage = func() {
		fmt.Fprintf(env.Stderr, "Usage: vortexdl %s [flags]\n\n%s\n\nFlags:\n", name, summary)
		fs.PrintDefaults()
	}
	return fs
}

// parse parses flags and rejects positional arguments, so a password typed
// by mistake as an argument is refused instead of silently ignored.
func parse(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return errHelpShown
		}
		return usageError{err.Error()}
	}
	if fs.NArg() > 0 {
		return usagef("unexpected argument %q (passwords go through --password-stdin, --generate or the prompt)", fs.Arg(0))
	}
	return nil
}

func requireFlag(name, value string) error {
	if strings.TrimSpace(value) == "" {
		return usagef("--%s is required", name)
	}
	return nil
}

// openForUsers opens the database and refuses to work on an unmigrated
// schema. Migrating is a deliberate step: `vortexdl migrate`, or starting the server.
func openForUsers(ctx context.Context, env Env) (*store.Store, *users.Service, error) {
	_, st, err := openMigrated(ctx, env)
	if err != nil {
		return nil, nil, err
	}
	return st, users.NewService(st), nil
}

// openMigrated loads the configuration and opens the database, refusing an
// unmigrated schema.
func openMigrated(ctx context.Context, env Env) (config.Config, *store.Store, error) {
	cfg, err := loadConfig(env)
	if err != nil {
		return cfg, nil, err
	}
	st, err := store.Open(ctx, cfg.DatabasePath)
	if err != nil {
		return cfg, nil, err
	}
	pending, err := st.HasPendingMigrations(ctx)
	if err != nil {
		st.Close()
		return cfg, nil, err
	}
	if pending {
		st.Close()
		return cfg, nil, fmt.Errorf("the database at %s needs migrating first: run `vortexdl migrate` (the server also does this on start)", st.Path)
	}
	return cfg, st, nil
}

type passwordFlags struct {
	stdin    *bool
	generate *bool
	force    *bool
}

func addPasswordFlags(fs *flag.FlagSet) passwordFlags {
	return passwordFlags{
		stdin:    fs.Bool("password-stdin", false, "read the password from standard input (one trailing newline is removed)"),
		generate: fs.Bool("generate", false, "generate a strong password and print it once on standard output"),
		force:    fs.Bool("force", false, "accept a password that breaks the password policy (recorded in the audit log)"),
	}
}

// validate rejects contradictory password flags before anything else runs.
func (pf passwordFlags) validate() error {
	if *pf.stdin && *pf.generate {
		return usagef("use either --password-stdin or --generate, not both")
	}
	return nil
}

// readPassword gets the new password from the source the flags select. The
// policy is checked here too, so an interactive user can see the reason
// before anything is written.
func readPassword(pf passwordFlags, env Env) (pw string, generated bool, err error) {
	switch {
	case *pf.stdin && *pf.generate:
		return "", false, usagef("use either --password-stdin or --generate, not both")
	case *pf.generate:
		pw, err = password.Generate()
		return pw, true, err
	case *pf.stdin:
		b, err := io.ReadAll(io.LimitReader(env.Stdin, maxPasswordInput+1))
		if err != nil {
			return "", false, fmt.Errorf("read password from stdin: %w", err)
		}
		if len(b) > maxPasswordInput {
			return "", false, errors.New("password on stdin is too long")
		}
		b = bytes.TrimSuffix(b, []byte("\n"))
		b = bytes.TrimSuffix(b, []byte("\r"))
		if len(b) == 0 {
			return "", false, errors.New("no password on stdin")
		}
		pw = string(b)
	default:
		if env.StdinIsTerminal == nil || !env.StdinIsTerminal() {
			return "", false, usagef("standard input is not a terminal: use --password-stdin or --generate " +
				"(with docker exec, add -it for the interactive prompt)")
		}
		first, err := env.ReadSecret("New password: ")
		if err != nil {
			return "", false, fmt.Errorf("read password: %w", err)
		}
		if !*pf.force {
			if err := password.CheckPolicy(first); err != nil {
				return "", false, err
			}
		}
		second, err := env.ReadSecret("Repeat password: ")
		if err != nil {
			return "", false, fmt.Errorf("read password: %w", err)
		}
		if first != second {
			return "", false, errors.New("the passwords do not match")
		}
		pw = first
	}
	if !*pf.force {
		if err := password.CheckPolicy(pw); err != nil {
			return "", false, err
		}
	}
	return pw, false, nil
}

func cmdUserCreate(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("user create", "Create an account.", env)
	username := fs.String("username", "", "username (3-64 characters: letters, digits, '_' or '-')")
	email := fs.String("email", "", "email address (optional)")
	role := fs.String("role", "user", "admin or user")
	ifNotExists := fs.Bool("if-not-exists", false, "succeed without changes if the username already exists")
	pf := addPasswordFlags(fs)
	if err := parse(fs, args); err != nil {
		return err
	}
	if err := requireFlag("username", *username); err != nil {
		return err
	}
	if err := users.ValidateUsername(*username); err != nil {
		return usageError{err.Error()}
	}
	if err := pf.validate(); err != nil {
		return err
	}

	st, svc, err := openForUsers(ctx, env)
	if err != nil {
		return err
	}
	defer st.Close()

	// Check before asking for a password, so --if-not-exists needs no input.
	if _, err := svc.Get(ctx, *username); err == nil {
		if *ifNotExists {
			fmt.Fprintf(env.Stderr, "User %q already exists; nothing changed.\n", *username)
			return nil
		}
		return users.ErrUsernameTaken
	} else if !errors.Is(err, users.ErrNotFound) {
		return err
	}

	pw, generated, err := readPassword(pf, env)
	if err != nil {
		return err
	}
	u, err := svc.Create(ctx, audit.CLI, users.CreateParams{
		Username:      *username,
		Email:         *email,
		Role:          *role,
		Password:      pw,
		EmailVerified: true,
		SkipPolicy:    *pf.force,
	})
	if errors.Is(err, users.ErrUsernameTaken) && *ifNotExists {
		fmt.Fprintf(env.Stderr, "User %q already exists; nothing changed.\n", *username)
		return nil
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(env.Stderr, "Created %s %q (id %d).\n", u.Role, u.Username, u.ID)
	if generated {
		fmt.Fprintln(env.Stdout, pw)
	}
	return nil
}

func cmdUserSetPassword(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("user set-password", "Set or generate a user's password. Signs the user out everywhere unless --keep-sessions is given.", env)
	username := fs.String("username", "", "the user")
	keep := fs.Bool("keep-sessions", false, "do not sign the user out of existing sessions")
	pf := addPasswordFlags(fs)
	if err := parse(fs, args); err != nil {
		return err
	}
	if err := requireFlag("username", *username); err != nil {
		return err
	}
	if err := pf.validate(); err != nil {
		return err
	}
	st, svc, err := openForUsers(ctx, env)
	if err != nil {
		return err
	}
	defer st.Close()

	// Fail on a wrong username before prompting for a password.
	if _, err := svc.Get(ctx, *username); err != nil {
		return err
	}
	pw, generated, err := readPassword(pf, env)
	if err != nil {
		return err
	}
	revoked, err := svc.SetPassword(ctx, audit.CLI, users.SetPasswordParams{
		Username:     *username,
		Password:     pw,
		KeepSessions: *keep,
		SkipPolicy:   *pf.force,
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(env.Stderr, "Password set for %q; %d session(s) signed out.\n", *username, revoked)
	if generated {
		fmt.Fprintln(env.Stdout, pw)
	}
	return nil
}

func cmdUserSetRole(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("user set-role", "Change a user's role. Signs the user out everywhere so the new role applies at once.", env)
	username := fs.String("username", "", "the user")
	role := fs.String("role", "", "admin or user")
	force := fs.Bool("force", false, "allow demoting the last admin (recovery only)")
	if err := parse(fs, args); err != nil {
		return err
	}
	if err := requireFlag("username", *username); err != nil {
		return err
	}
	if err := requireFlag("role", *role); err != nil {
		return err
	}
	st, svc, err := openForUsers(ctx, env)
	if err != nil {
		return err
	}
	defer st.Close()

	changed, err := svc.SetRole(ctx, audit.CLI, *username, *role, *force)
	if errors.Is(err, users.ErrLastAdmin) {
		return fmt.Errorf("%w (use --force to override)", err)
	}
	if err != nil {
		return err
	}
	if !changed {
		fmt.Fprintf(env.Stderr, "%q is already %s; nothing changed.\n", *username, *role)
		return nil
	}
	fmt.Fprintf(env.Stderr, "%q is now %s.\n", *username, *role)
	return nil
}

func cmdUserRevokeSessions(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("user revoke-sessions", "Sign a user out everywhere.", env)
	username := fs.String("username", "", "the user")
	if err := parse(fs, args); err != nil {
		return err
	}
	if err := requireFlag("username", *username); err != nil {
		return err
	}
	st, svc, err := openForUsers(ctx, env)
	if err != nil {
		return err
	}
	defer st.Close()

	n, err := svc.RevokeSessions(ctx, audit.CLI, *username)
	if err != nil {
		return err
	}
	fmt.Fprintf(env.Stderr, "%d session(s) of %q signed out.\n", n, *username)
	return nil
}

type userJSON struct {
	ID            int64     `json:"id"`
	Username      string    `json:"username"`
	Email         *string   `json:"email"`
	Role          string    `json:"role"`
	EmailVerified bool      `json:"email_verified"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

func cmdUserList(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("user list", "List accounts.", env)
	asJSON := fs.Bool("json", false, "print JSON instead of a table")
	if err := parse(fs, args); err != nil {
		return err
	}
	st, svc, err := openForUsers(ctx, env)
	if err != nil {
		return err
	}
	defer st.Close()

	list, err := svc.List(ctx)
	if err != nil {
		return err
	}
	if *asJSON {
		out := make([]userJSON, 0, len(list))
		for _, u := range list {
			j := userJSON{ID: u.ID, Username: u.Username, Role: u.Role, EmailVerified: u.EmailVerified,
				CreatedAt: u.CreatedAt.UTC(), UpdatedAt: u.UpdatedAt.UTC()}
			if u.Email != "" {
				j.Email = &u.Email
			}
			out = append(out, j)
		}
		enc := json.NewEncoder(env.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	}
	tw := tabwriter.NewWriter(env.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tUSERNAME\tROLE\tEMAIL\tCREATED")
	for _, u := range list {
		email := u.Email
		if email == "" {
			email = "-"
		}
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\n", u.ID, u.Username, u.Role, email, u.CreatedAt.UTC().Format("2006-01-02"))
	}
	return tw.Flush()
}
