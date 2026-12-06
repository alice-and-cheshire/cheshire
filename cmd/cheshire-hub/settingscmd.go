package main

// settingscmd.go — settings against the same database as the hub's:
//
//	cheshire-hub settings list [-set]                    key, source (env, db, default) and whether set; no values
//	cheshire-hub settings import-env [-dry-run] [-keys K1,K2]
//
// import-env moves a deployment configured by environment to settings in the UI: the command
// copies the current values of the variables into the database (secrets encrypted, edit author
// cli:import-env); after it the variables are removed from the deployment and the hub restarted.
// While a variable is set, it takes precedence over the database. Values are never printed: only
// key names.

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/alice-and-cheshire/cheshire/internal/settings"
	"github.com/alice-and-cheshire/cheshire/internal/store"
	"github.com/alice-and-cheshire/cheshire/internal/store/legacy"
)

const settingsUsage = "usage: cheshire-hub settings list [-set] | settings import-env [-dry-run] [-keys K1,K2]"

func settingsCommand(ctx context.Context, st *store.Store, _ *slog.Logger, _ settings.Bootstrap, args []string) error {
	if len(args) == 0 {
		return usageError(settingsUsage)
	}
	switch args[0] {
	case "list":
		fs := flag.NewFlagSet("settings list", flag.ContinueOnError)
		onlySet := fs.Bool("set", false, "only keys that have a value")
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() > 0 {
			return usageError(settingsUsage)
		}
		return settingsList(ctx, st, settings.Env, *onlySet, os.Stdout)
	case "import-env":
		fs := flag.NewFlagSet("settings import-env", flag.ContinueOnError)
		dry := fs.Bool("dry-run", false, "show what would be written, write nothing")
		keys := fs.String("keys", "", "comma-separated keys to import (default: every importable key set in the environment)")
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() > 0 {
			return usageError(settingsUsage)
		}
		var only []string
		for _, k := range strings.Split(*keys, ",") {
			if k = strings.TrimSpace(k); k != "" {
				only = append(only, k)
			}
		}
		return settingsImportEnv(ctx, st, settings.Env, only, *dry, os.Stdout)
	}
	return usageError(settingsUsage)
}

// Where a value comes from in the list output.
const (
	listEnv     = "env"
	listDB      = "db"
	listDefault = "default"
)

// settingsList — every catalog key: the source of the effective value and whether it is set. NOTE
// says that the database already holds a value under the environment variable (it can be
// removed), that the database row cannot be decrypted, or that import-env wrote it.
func settingsList(ctx context.Context, st *store.Store, env settings.Source, onlySet bool, out io.Writer) error {
	rows, err := st.SettingRows(ctx)
	if err != nil {
		return err
	}
	stored := map[string]store.SettingRow{}
	for _, r := range rows {
		stored[r.Key] = r
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "KEY\tPAGE\tSOURCE\tSET\tNOTE")
	for _, k := range settings.All() {
		row, inDB := stored[k.Name]
		dbValue := inDB && !k.FromEnvOnly() && !row.Broken && strings.TrimSpace(row.Value) != ""
		source := listDefault
		switch {
		case store.EnvHas(env, k.Name):
			source = listEnv
		case dbValue:
			source = listDB
		}
		if onlySet && source == listDefault {
			continue
		}
		var notes []string
		switch {
		case source == listEnv && dbValue:
			notes = append(notes, "db value waits under the env var")
		case inDB && row.Broken:
			notes = append(notes, "db value does not decrypt")
		case inDB && k.FromEnvOnly():
			notes = append(notes, "db row ignored: environment only")
		}
		if dbValue && row.UpdatedBy == legacy.ImportedByCLI {
			notes = append(notes, "imported by import-env")
		}
		page := k.Page()
		if k.FromEnvOnly() {
			page = "env only"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", k.Name, page, source, yesNo(source != listDefault), strings.Join(notes, "; "))
	}
	return tw.Flush()
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// settingsImportEnv — the move and a per-key report.
func settingsImportEnv(ctx context.Context, st *store.Store, env settings.Source, only []string, dry bool, out io.Writer) error {
	res, err := legacy.ImportEnv(ctx, st, env, only, dry)
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "KEY\tSTATUS\tDETAIL")
	var moved, stay []string
	for _, r := range res {
		fmt.Fprintf(tw, "%s\t%s\t%s\n", r.Key, r.Status, r.Detail)
		switch r.Status {
		case legacy.EnvWritten, legacy.EnvWould, legacy.EnvUnchanged:
			moved = append(moved, r.Key)
		case legacy.EnvSkipped, legacy.EnvInvalid:
			stay = append(stay, r.Key)
		}
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	switch {
	case len(res) == 0:
		fmt.Fprintln(out, "Nothing to import: no setting is set in the environment.")
	case dry:
		fmt.Fprintln(out, "Dry run: nothing was written.")
	case len(moved) > 0:
		fmt.Fprintf(out, "The database now holds: %s.\nRemove these variables from the deployment and restart the hub; "+
			"while a variable is set, it still wins over the database.\n", strings.Join(moved, ", "))
	}
	if len(stay) > 0 {
		fmt.Fprintf(out, "Stay in the environment: %s.\n", strings.Join(stay, ", "))
	}
	return nil
}
