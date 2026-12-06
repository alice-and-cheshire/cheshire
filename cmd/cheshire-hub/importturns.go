package main

// importturns.go — cheshire-hub import turns-clickhouse: a one-time move of the old turn journal
// from ClickHouse (otel.cheshire_turns, the OTLP record body is the turn's JSON) into the turns
// table of the hub's database. Address and login: CLICKHOUSE_URL, CLICKHOUSE_USER,
// CLICKHOUSE_PASSWORD from the environment or the database. Keyed by turn id: a rerun doubles
// nothing. Prints only numbers, never any text.

import (
	"context"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/settings"
	"github.com/alice-and-cheshire/cheshire/internal/store"
	"github.com/alice-and-cheshire/cheshire/internal/turnlog"
)

const importTurnsUsage = "usage: cheshire-hub import turns-clickhouse [-dry-run] [-table database.table]"

// importTurnsBatch — turns per transaction: SQLite writes a batch at once, not one fsync per turn.
const importTurnsBatch = 500

// importTurnsTimeout — the import's ceiling: the table is read whole, which takes longer than other subcommands.
const importTurnsTimeout = time.Hour

// turnImport — the import's result.
type turnImport struct {
	turnlog.ExportStats
	Imported, Present int
}

func importTurnsCommand(ctx context.Context, st *store.Store, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("import turns-clickhouse", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dry := fs.Bool("dry-run", false, "count what would be imported, write nothing")
	table := fs.String("table", turnlog.DefaultClickHouseTable, "ClickHouse table with the turn records")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		return usageError(importTurnsUsage)
	}
	snap, _, err := st.Settings(ctx)
	if err != nil {
		return fmt.Errorf("settings: %w", err)
	}
	src := store.Source(settings.Env, snap)
	ch := turnlog.NewClickHouse(settings.String(src, "CLICKHOUSE_URL", ""), settings.String(src, "CLICKHOUSE_USER", ""),
		settings.Raw(src, "CLICKHOUSE_PASSWORD"))
	if ch == nil {
		return usageError("CLICKHOUSE_URL is not set (environment or database)")
	}
	ch.Table = *table
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), importTurnsTimeout)
	defer cancel()
	var res turnImport
	if *dry {
		// A dry run writes everything in a transaction that is rolled back: the numbers are exact.
		err = st.RollbackTx(ctx, func(tx *store.Tx) error {
			res, err = importTurns(ctx, ch, &tx.Conn)
			return err
		})
	} else {
		res, err = importTurns(ctx, ch, &st.Conn)
	}
	verb := "imported"
	if *dry {
		verb = "would import"
	}
	fmt.Fprintf(out, "turns-clickhouse: read %d, %s %d, already present %d, unreadable %d\n",
		res.Rows, verb, res.Imported, res.Present, res.Skipped)
	return err
}

// importTurns — every record of ch into the database in batches; ones already written are skipped by id.
func importTurns(ctx context.Context, ch *turnlog.ClickHouse, c *store.Conn) (turnImport, error) {
	var res turnImport
	batch := make([]turnlog.Turn, 0, importTurnsBatch)
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		n, err := c.PutTurns(ctx, batch)
		if err != nil {
			return err
		}
		res.Imported += n
		res.Present += len(batch) - n
		batch = batch[:0]
		return nil
	}
	stats, err := ch.Each(ctx, func(t turnlog.Turn) error {
		batch = append(batch, t)
		if len(batch) == importTurnsBatch {
			return flush()
		}
		return nil
	})
	res.ExportStats = stats
	if err != nil {
		return res, err
	}
	return res, flush()
}
