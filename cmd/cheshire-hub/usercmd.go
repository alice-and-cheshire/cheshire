package main

// usercmd.go — subcommands against the same database as the hub (the same CHESHIRE_DATABASE_URL,
// CHESHIRE_DATA_DIR, CHESHIRE_SECRET_KEY): the recovery path when nobody can log in to the UI, and
// a manual one-time import.
//
//	cheshire-hub user list
//	cheshire-hub user add <name> [-role admin|member] [-name "Display name"]   password on the first line of stdin
//	cheshire-hub user passwd <name>                                             password on the first line of stdin
//	cheshire-hub import [-dry-run] [-redo <source>]
//	cheshire-hub import turns-clickhouse [-dry-run] [-table <db.table>]   importturns.go
//	cheshire-hub settings list [-set] | settings import-env [-dry-run] [-keys K1,K2]   settingscmd.go
//	cheshire-hub store copy -to <postgres DSN> [-dry-run] [-force]   database move, storecmd.go
//	cheshire-hub healthcheck                     GET /healthz of its own hub (compose HEALTHCHECK: the image has no curl)
//
// The password is not read from arguments: they show up in ps and the shell history.

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/auth"
	"github.com/alice-and-cheshire/cheshire/internal/settings"
	"github.com/alice-and-cheshire/cheshire/internal/store"
	"github.com/alice-and-cheshire/cheshire/internal/store/legacy"
)

// subcommand — the subcommand from args (without the program name); handled=false means a hub start.
func subcommand(args []string) (handled bool, code int) {
	if len(args) == 0 {
		return false, 0
	}
	var run func(ctx context.Context, st *store.Store, log *slog.Logger, boot settings.Bootstrap, args []string) error
	// precheck — before opening the database: Open creates a missing SQLite file and secret.key.
	var precheck func(boot settings.Bootstrap) error
	switch args[0] {
	case "healthcheck":
		return true, healthcheck(settings.BootstrapFrom(settings.Env).ListenAddr)
	case "user":
		run = userCommand
	case "import":
		run = importCommand
	case "settings":
		run = settingsCommand
	case "store":
		run, precheck = storeCommand, storeSourceCheck
	default:
		return false, 0
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	boot := settings.BootstrapFrom(settings.Env)
	if precheck != nil {
		if err := precheck(boot); err != nil {
			fmt.Fprintln(os.Stderr, "cheshire-hub:", err)
			return true, 1
		}
	}
	st, err := openStore(ctx, log, boot)
	if err != nil {
		fmt.Fprintln(os.Stderr, "cheshire-hub:", err)
		return true, 1
	}
	defer func() { _ = st.Close() }()
	if err := run(ctx, st, log, boot, args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "cheshire-hub:", err)
		var usage usageError
		if errors.As(err, &usage) {
			return true, 2
		}
		return true, 1
	}
	return true, 0
}

type usageError string

func (e usageError) Error() string { return string(e) }

const userUsage = "usage: cheshire-hub user list | user add <name> [-role admin|member] [-name display] | user passwd <name> (password on stdin)"

func userCommand(ctx context.Context, st *store.Store, _ *slog.Logger, _ settings.Bootstrap, args []string) error {
	if len(args) == 0 {
		return usageError(userUsage)
	}
	switch args[0] {
	case "list":
		return userList(ctx, st, os.Stdout)
	case "add":
		fs := flag.NewFlagSet("user add", flag.ContinueOnError)
		role := fs.String("role", "admin", "admin or member")
		display := fs.String("name", "", "display name")
		if len(args) < 2 {
			return usageError(userUsage)
		}
		if err := fs.Parse(args[2:]); err != nil {
			return usageError(userUsage)
		}
		pw, err := readPassword(os.Stdin)
		if err != nil {
			return err
		}
		return userAdd(ctx, st, args[1], *display, auth.Role(*role), pw)
	case "passwd":
		if len(args) != 2 {
			return usageError(userUsage)
		}
		pw, err := readPassword(os.Stdin)
		if err != nil {
			return err
		}
		return userPasswd(ctx, st, args[1], pw)
	}
	return usageError(userUsage)
}

// readPassword — the first line of stdin without the newline.
func readPassword(r io.Reader) (string, error) {
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	pw := strings.TrimRight(line, "\r\n")
	if err := auth.CheckPasswordPolicy(pw); err != nil {
		return "", fmt.Errorf("password from stdin: %w", err)
	}
	return pw, nil
}

func userList(ctx context.Context, st *store.Store, out io.Writer) error {
	users, err := st.ListUsers(ctx)
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "USERNAME\tROLE\tDISABLED\tPASSWORD\tPERSON\tCREATED")
	for _, u := range users {
		fmt.Fprintf(tw, "%s\t%s\t%v\t%v\t%s\t%s\n", u.Username, u.Role, u.Disabled, u.PasswordHash != "", u.PersonID,
			u.CreatedAt.Format(time.DateOnly))
	}
	return tw.Flush()
}

func userAdd(ctx context.Context, st *store.Store, name, display string, role auth.Role, pw string) error {
	if !role.Valid() {
		return usageError("role must be admin or member")
	}
	hash, err := auth.HashPassword(pw)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	return st.CreateUser(ctx, auth.Account{ID: newUserID(), Username: name, DisplayName: display, Role: role,
		PasswordHash: hash, CreatedAt: now, UpdatedAt: now})
}

// userPasswd — a new password; the user is enabled as well and their sessions are closed.
func userPasswd(ctx context.Context, st *store.Store, name, pw string) error {
	u, err := st.UserByName(ctx, name)
	if err != nil {
		return err
	}
	if u.PasswordHash, err = auth.HashPassword(pw); err != nil {
		return err
	}
	u.Disabled = false
	if err := st.UpdateUser(ctx, u); err != nil {
		return err
	}
	return st.DeleteUserSessions(ctx, u.ID)
}

func newUserID() string { return auth.HashToken(auth.NewAPIToken())[:16] }

const importUsage = "usage: cheshire-hub import [-dry-run] [-redo stations|voices|memory|owners|spotify] | import turns-clickhouse [-dry-run] [-table database.table]"

// importCommand — a manual one-time import: -dry-run shows what would be moved and writes nothing;
// -redo removes a source's mark so it is moved again.
func importCommand(ctx context.Context, st *store.Store, log *slog.Logger, boot settings.Bootstrap, args []string) error {
	if len(args) > 0 && args[0] == "turns-clickhouse" {
		return importTurnsCommand(ctx, st, args[1:], os.Stdout)
	}
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	dry := fs.Bool("dry-run", false, "show what would be imported, write nothing")
	redo := fs.String("redo", "", "import this source again")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		return usageError(importUsage)
	}
	if *redo != "" {
		if *dry {
			return usageError("-redo and -dry-run do not go together")
		}
		if err := legacy.Redo(ctx, st, *redo); err != nil {
			return err
		}
	}
	res, err := legacy.Import(ctx, st, legacy.Input{Env: settings.Env, VoiceDir: boot.VoiceDir, SpotifyDir: boot.SpotifyDir}, log, *dry)
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "SOURCE\tSTATUS\tCOUNT\tDETAIL")
	for _, r := range res {
		fmt.Fprintf(tw, "%s\t%s\t%d\t%s\n", r.Source, r.Status, r.Count, r.Detail)
	}
	_ = tw.Flush()
	return err
}

// healthcheck — 0 if the hub at this same address answers /healthz (and its database with it).
func healthcheck(listen string) int {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		fmt.Fprintln(os.Stderr, "cheshire-hub: LISTEN_ADDR:", err)
		return 1
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	c := &http.Client{Timeout: 4 * time.Second}
	resp, err := c.Get("http://" + net.JoinHostPort(host, port) + "/healthz")
	if err != nil {
		fmt.Fprintln(os.Stderr, "cheshire-hub:", err)
		return 1
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintln(os.Stderr, "cheshire-hub: /healthz:", resp.Status)
		return 1
	}
	return 0
}
