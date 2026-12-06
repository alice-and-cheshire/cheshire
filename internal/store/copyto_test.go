package store

import (
	"context"
	"strconv"
	"strings"
	"testing"
)

// CopyTo refusals word for word: different schema versions (before the transactions) and a table
// copied only in part. On an error before the transactions the result is empty; in the middle of a
// copy it holds the tables written before the refusal (rolled back with the transaction).
func TestCopyToErrorTexts(t *testing.T) {
	ctx := context.Background()
	src := openSQLite(t, testKey)
	fillStore(t, src)

	newer := openSQLite(t, testKey)
	if _, err := newer.exec(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (9999, 0)`); err != nil {
		t.Fatal(err)
	}
	sv, err := src.SchemaVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	res, err := src.CopyTo(ctx, newer)
	want := "store copy: source schema " + strconv.Itoa(sv) + ", target schema 9999: open both with the same hub"
	if err == nil || err.Error() != want || res.Tables != nil || res.Sequences != 0 {
		t.Fatalf("schema mismatch: %+v %v", res, err)
	}

	dst := openSQLite(t, testKey)
	if _, err := dst.exec(ctx, `ALTER TABLE turns ADD COLUMN extra TEXT`); err != nil {
		t.Fatal(err)
	}
	res, err = src.CopyTo(ctx, dst)
	if err == nil || len(res.Tables) == 0 || res.Tables[len(res.Tables)-1].Table == "turns" {
		t.Fatalf("columns differ: %+v %v", res, err)
	}
	if !strings.HasPrefix(err.Error(), "store copy: turns: columns differ: source [") {
		t.Fatalf("columns differ: %v", err)
	}
}
