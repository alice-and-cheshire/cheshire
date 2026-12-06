package legacy

// envimport.go: moving settings from the environment into the database on the administrator's
// command (cheshire-hub settings import-env), for a deployment that was configured with variables
// and wants to edit settings in the UI from now on. Unlike the old automatic import (dropEnvCopies
// deletes its copies), this is a deliberate step: the command writes the current values, then the
// variables are removed from the deployment, and the hub runs with the same values from the
// database. While a variable is set it wins over the database, as always.

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/alice-and-cheshire/cheshire/internal/settings"
	"github.com/alice-and-cheshire/cheshire/internal/store"
)

// ImportedByCLI is the updated_by of the rows import-env wrote. Not "import": rows with that mark
// are copies made by earlier builds, and the hub deletes them at every start.
const ImportedByCLI = "cli:import-env"

// The outcome for a key.
const (
	EnvWritten   = "written"
	EnvWould     = "would write"
	EnvUnchanged = "unchanged"
	EnvNotSet    = "not set"
	EnvSkipped   = "skipped"
	EnvInvalid   = "invalid"
)

// EnvResult is what was done with a key. It never holds the value: the command's output ends up
// in the terminal and in CI logs.
type EnvResult struct {
	Key    string
	Status string
	// Detail is the reason for skipping, the variable name (the key's old name), "replaces another value".
	Detail string
}

// ImportEnv moves values from env into the database settings. only limits it to these keys
// (catalog names); empty means all catalog keys set in env. Keys that cannot be moved
// (settings.Key.Importable) and those failing the type check are skipped with a reason. A value
// equal to the saved one is not rewritten: running again changes nothing. dryRun only shows. All
// writes are one transaction.
func ImportEnv(ctx context.Context, st *store.Store, env settings.Source, only []string, dryRun bool) ([]EnvResult, error) {
	keys, err := envKeys(env, only)
	if err != nil {
		return nil, err
	}
	snap, _, err := st.Settings(ctx)
	if err != nil {
		return nil, err
	}
	var out []EnvResult
	writes := map[string]string{}
	for _, k := range keys {
		r := EnvResult{Key: k.Name}
		v := settings.Raw(env, k.Name)
		if !k.Secret {
			v = strings.TrimSpace(v)
		}
		switch {
		case k.Importable() != "":
			r.Status, r.Detail = EnvSkipped, k.Importable()+": stays in the environment"
		case strings.TrimSpace(v) == "":
			r.Status = EnvNotSet
		case settings.Check(k, v) != nil:
			r.Status, r.Detail = EnvInvalid, settings.Check(k, v).Error()
		case snap[k.Name] == v:
			r.Status = EnvUnchanged
		default:
			r.Status = EnvWritten
			if dryRun {
				r.Status = EnvWould
			}
			var notes []string
			if n := envNameOf(env, k); n != k.Name {
				notes = append(notes, "from "+n)
			}
			if strings.TrimSpace(snap[k.Name]) != "" {
				notes = append(notes, "replaces a different stored value")
			}
			r.Detail = strings.Join(notes, "; ")
			writes[k.Name] = v
		}
		out = append(out, r)
	}
	if dryRun || len(writes) == 0 {
		return out, nil
	}
	err = st.InTx(ctx, func(tx *store.Tx) error {
		for _, name := range slices.Sorted(maps.Keys(writes)) {
			if err := tx.PutSetting(ctx, name, writes[name], ImportedByCLI); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// envKeys returns the keys to move: set in env (under the new or an old name) or named in only.
func envKeys(env settings.Source, only []string) ([]settings.Key, error) {
	if len(only) == 0 {
		var out []settings.Key
		for _, k := range settings.All() {
			if settings.Has(env, k.Name) {
				out = append(out, k)
			}
		}
		return out, nil
	}
	var out []settings.Key
	for _, name := range only {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		k, ok := settings.Get(name)
		if !ok {
			return nil, fmt.Errorf("%s: not a setting (use the current name, not an old alias)", name)
		}
		if !slices.ContainsFunc(out, func(x settings.Key) bool { return x.Name == k.Name }) {
			out = append(out, k)
		}
	}
	return out, nil
}

// envNameOf returns the name the key is set under in env: the new one or one of the old ones.
func envNameOf(env settings.Source, k settings.Key) string {
	for _, n := range append([]string{k.Name}, k.Aliases...) {
		if v, ok := env.Lookup(n); ok && strings.TrimSpace(v) != "" {
			return n
		}
	}
	return k.Name
}
