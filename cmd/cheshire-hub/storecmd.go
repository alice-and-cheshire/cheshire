package main

// storecmd.go — cheshire-hub store copy: moves the hub's database (usually SQLite → Postgres) in
// one command. The source is the hub's database from its own environment (CHESHIRE_DATA_DIR,
// CHESHIRE_DATABASE_URL, CHESHIRE_SECRET_KEY), the target is -to. The target is migrated, rows are
// copied byte for byte in one transaction (store.CopyTo), then counts, table fingerprints and
// secrets are compared (store.VerifyCopy). Prints only table names and numbers. The hub is stopped
// during the copy: docs/operations.md.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/settings"
	"github.com/alice-and-cheshire/cheshire/internal/store"
)

const storeUsage = "usage: cheshire-hub store copy -to <postgres DSN> [-dry-run] [-force]"

// storeCopyTimeout — the copy's ceiling: the turn journal can be large.
const storeCopyTimeout = time.Hour

// copyOptions — the store copy flags and what the command needs to know about the source.
type copyOptions struct {
	To     string
	DryRun bool
	Force  bool
	// SourceDSN — the hub's CHESHIRE_DATABASE_URL (or the default SQLite).
	SourceDSN string
	// KeyFile — the secrets key was read from this file (CHESHIRE_SECRET_KEY not set); "" — from the environment.
	KeyFile string
}

func storeCommand(ctx context.Context, st *store.Store, _ *slog.Logger, boot settings.Bootstrap, args []string) error {
	if len(args) == 0 || args[0] != "copy" {
		return usageError(storeUsage)
	}
	fs := flag.NewFlagSet("store copy", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	to := fs.String("to", "", "target database, postgres://…")
	dry := fs.Bool("dry-run", false, "check the target and show what would be copied, write nothing")
	force := fs.Bool("force", false, "copy into a target that already has the schema (its tables must still be empty)")
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() > 0 || strings.TrimSpace(*to) == "" {
		return usageError(storeUsage)
	}
	key, _, err := store.LoadKey(boot.SecretKey, boot.DataDir, st.Dialect())
	if err != nil {
		return err
	}
	o := copyOptions{To: strings.TrimSpace(*to), DryRun: *dry, Force: *force, SourceDSN: boot.DatabaseURL}
	if strings.TrimSpace(boot.SecretKey) == "" {
		o.KeyFile = filepath.Join(boot.DataDir, store.KeyFile)
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), storeCopyTimeout)
	defer cancel()
	return storeCopy(ctx, st, key, o, os.Stdout)
}

// storeSourceCheck — before opening the source: store copy reads the hub's existing database. Open
// would create an empty database in place of a missing file, and LoadKey a new secret.key, and the
// copy would come from the wrong directory (CHESHIRE_DATA_DIR not as the hub's).
func storeSourceCheck(boot settings.Bootstrap) error {
	d, err := store.DialectOf(boot.DatabaseURL)
	if err != nil || d != store.SQLite {
		return err
	}
	path := strings.TrimPrefix(strings.TrimSpace(boot.DatabaseURL), "sqlite://")
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("no hub database at %s: run store copy with the hub's CHESHIRE_DATA_DIR / CHESHIRE_DATABASE_URL (%w)", path, err)
	}
	if strings.TrimSpace(boot.SecretKey) == "" {
		keyPath := filepath.Join(boot.DataDir, store.KeyFile)
		if _, err := os.Stat(keyPath); err != nil {
			return fmt.Errorf("no CHESHIRE_SECRET_KEY and no %s: run store copy with the hub's secret key (%w)", keyPath, err)
		}
	}
	return nil
}

func storeCopy(ctx context.Context, src *store.Store, key []byte, o copyOptions, out io.Writer) error {
	d, err := store.DialectOf(o.To)
	if err != nil {
		return usageError("-to: " + strings.TrimPrefix(err.Error(), "CHESHIRE_DATABASE_URL: "))
	}
	if d != store.Postgres {
		return usageError("-to must be a postgres:// DSN")
	}
	if o.To == strings.TrimSpace(o.SourceDSN) {
		return usageError("-to is the hub's own database")
	}
	srcVer, err := src.SchemaVersion(ctx)
	if err != nil {
		return err
	}
	counts, err := src.Counts(ctx)
	if err != nil {
		return err
	}
	var total int64
	for _, c := range counts {
		total += c.Rows
	}
	if total == 0 {
		return errors.New("the source database has no rows: is this the hub's CHESHIRE_DATA_DIR / CHESHIRE_DATABASE_URL?")
	}
	target, err := store.InspectTarget(ctx, o.To)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "source: %s (schema %d)\n", src.Where(), srcVer)
	if target.SchemaVersion > 0 {
		fmt.Fprintf(out, "target: %s (schema %d)\n", target.Where, target.SchemaVersion)
	} else {
		fmt.Fprintf(out, "target: %s (no schema yet)\n", target.Where)
	}
	secrets, err := src.CheckSecrets(ctx)
	if err != nil {
		return err
	}
	refused := target.Check(o.Force)

	if o.DryRun {
		tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "TABLE\tROWS")
		for _, c := range counts {
			fmt.Fprintf(tw, "%s\t%d\n", c.Table, c.Rows)
		}
		_ = tw.Flush()
		printSecrets(out, "source", secrets)
		if refused != nil {
			return fmt.Errorf("dry run: the copy would be refused: %w", refused)
		}
		fmt.Fprintf(out, "dry run: would copy %d rows in %d tables; nothing written\n", total, len(counts))
		return nil
	}
	if refused != nil {
		return refused
	}

	dst, err := store.Open(ctx, o.To, key)
	if err != nil {
		return err
	}
	defer func() { _ = dst.Close() }()
	res, err := src.CopyTo(ctx, dst)
	if err != nil {
		return fmt.Errorf("%w\nnothing was copied (the transaction rolled back); the target keeps the schema, so rerun with -force", err)
	}
	v, err := store.VerifyCopy(ctx, src, dst)
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "TABLE\tSOURCE\tTARGET\tCONTENT")
	for _, t := range v.Tables {
		same := "same"
		if !t.SameContent {
			same = "DIFFERENT"
		}
		fmt.Fprintf(tw, "%s\t%d\t%d\t%s\n", t.Table, t.Source, t.Target, same)
	}
	_ = tw.Flush()
	printSecrets(out, "target", v.Target)
	if res.Sequences > 0 {
		fmt.Fprintf(out, "sequences reset: %d\n", res.Sequences)
	}
	if err := v.Err(); err != nil {
		return err
	}
	fmt.Fprintf(out, "copied %d rows in %d tables\n", total, len(res.Tables))
	fmt.Fprintln(out, "next: set CHESHIRE_DATABASE_URL to the target, start the hub, keep the source as a backup")
	if o.KeyFile != "" {
		fmt.Fprintf(out, "the secret key came from %s: a hub on Postgres needs that file's content as CHESHIRE_SECRET_KEY\n", o.KeyFile)
	}
	return nil
}

// printSecrets — how many secrets the key opens, without places or values.
func printSecrets(out io.Writer, where string, s store.SecretCheck) {
	fmt.Fprintf(out, "secrets in %s: %d sealed, %d decrypt with this key\n", where, s.Sealed, s.Sealed-s.Broken)
	if s.Broken > 0 {
		fmt.Fprintf(out, "warning: %d sealed values do not decrypt with this key; they are copied as they are, "+
			"and the hub treats them as unset unless it runs with the key that sealed them\n", s.Broken)
	}
}
