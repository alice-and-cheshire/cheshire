package store

// copyverify.go: checking a copy (copy.go) after the write: for every table the row count and a
// fingerprint of the content, and that the target's secrets open with the same key in exactly the
// same places as in the source. Only table names and numbers go out: no values, no setting key names.

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/mcpreg"
)

// TableCheck is a table in the source and in the target.
type TableCheck struct {
	Table          string
	Source, Target int64
	// SameContent: the row fingerprints match (row order does not matter).
	SameContent bool
}

// SecretCheck counts the database's encrypted values and those its key does not open.
type SecretCheck struct {
	// Sealed is how many values are encrypted (secret settings, integration tokens, env and
	// headers of MCP servers).
	Sealed int
	// Broken is how many of them did not decrypt.
	Broken int
	// broken are the locations that did not decrypt ("settings/KEY"): to compare source and target without printing.
	broken []string
}

// Verification is the outcome of checking a copy.
type Verification struct {
	Tables         []TableCheck
	Source, Target SecretCheck
}

// Err reports that the copy does not match the source; nil means it does.
func (v Verification) Err() error {
	var bad []string
	for _, t := range v.Tables {
		switch {
		case t.Source != t.Target:
			bad = append(bad, fmt.Sprintf("%s: %d rows in source, %d in target", t.Table, t.Source, t.Target))
		case !t.SameContent:
			bad = append(bad, t.Table+": rows differ")
		}
	}
	if v.Source.Sealed != v.Target.Sealed {
		bad = append(bad, fmt.Sprintf("secrets: %d sealed values in source, %d in target", v.Source.Sealed, v.Target.Sealed))
	}
	if !slices.Equal(v.Source.broken, v.Target.broken) {
		bad = append(bad, fmt.Sprintf("secrets: %d do not decrypt in source, %d in target", v.Source.Broken, v.Target.Broken))
	}
	if len(bad) == 0 {
		return nil
	}
	return fmt.Errorf("store copy: verification failed: %s", strings.Join(bad, "; "))
}

// VerifyCopy compares src and dst after CopyTo: every table with its own read of both databases.
func VerifyCopy(ctx context.Context, src, dst *Store) (Verification, error) {
	var v Verification
	for _, t := range copyTables {
		sn, sd, err := src.tableDigest(ctx, t)
		if err != nil {
			return v, fmt.Errorf("store: verify source %s: %w", t, err)
		}
		dn, dd, err := dst.tableDigest(ctx, t)
		if err != nil {
			return v, fmt.Errorf("store: verify target %s: %w", t, err)
		}
		v.Tables = append(v.Tables, TableCheck{Table: t, Source: sn, Target: dn, SameContent: sd == dd})
	}
	var err error
	if v.Source, err = src.CheckSecrets(ctx); err != nil {
		return v, fmt.Errorf("store: verify source secrets: %w", err)
	}
	if v.Target, err = dst.CheckSecrets(ctx); err != nil {
		return v, fmt.Errorf("store: verify target secrets: %w", err)
	}
	return v, nil
}

// tableDigest returns the row count and fingerprint of a table: the sha256 of the sorted row
// fingerprints, a row being the columns by name with the value's type. Row order plays no part:
// SQLite and Postgres sort text differently. A string and []byte are indistinguishable: drivers
// return TEXT and BLOB differently.
func (c *Conn) tableDigest(ctx context.Context, table string) (int64, string, error) {
	cols, err := c.columns(ctx, table)
	if err != nil {
		return 0, "", err
	}
	slices.Sort(cols)
	rows, err := c.query(ctx, `SELECT `+strings.Join(cols, ", ")+` FROM `+table)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = rows.Close() }()
	var sums []string
	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return 0, "", err
		}
		h := sha256.New()
		for i, v := range vals {
			writeField(h, cols[i], v)
		}
		sums = append(sums, hex.EncodeToString(h.Sum(nil)))
	}
	if err := rows.Err(); err != nil {
		return 0, "", err
	}
	slices.Sort(sums)
	h := sha256.New()
	for _, s := range sums {
		h.Write([]byte(s))
	}
	return int64(len(sums)), hex.EncodeToString(h.Sum(nil)), nil
}

func writeField(h hash.Hash, name string, v any) {
	var tag byte
	var data []byte
	switch x := v.(type) {
	case nil:
		tag = 'n'
	case int64:
		tag, data = 'i', strconv.AppendInt(nil, x, 10)
	case int32:
		tag, data = 'i', strconv.AppendInt(nil, int64(x), 10)
	case int:
		tag, data = 'i', strconv.AppendInt(nil, int64(x), 10)
	case string:
		tag, data = 's', []byte(x)
	case []byte:
		tag, data = 's', x
	case time.Time:
		tag, data = 't', []byte(x.UTC().Format(time.RFC3339Nano))
	default:
		tag, data = 'o', fmt.Appendf(nil, "%T:%v", x, x)
	}
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], uint64(len(name)))
	h.Write(n[:])
	h.Write([]byte(name))
	h.Write([]byte{tag})
	binary.BigEndian.PutUint64(n[:], uint64(len(data)))
	h.Write(n[:])
	h.Write(data)
}

// CheckSecrets opens every encrypted value with the database key: secret settings, integration
// tokens, env and headers of MCP servers.
func (c *Conn) CheckSecrets(ctx context.Context) (SecretCheck, error) {
	var sc SecretCheck
	try := func(where, raw string) {
		sc.Sealed++
		if _, err := c.open(where, raw); err != nil {
			sc.Broken++
			sc.broken = append(sc.broken, where)
		}
	}
	type pair struct{ k, v string }
	read := func(q string) ([]pair, error) {
		rows, err := c.query(ctx, q)
		if err != nil {
			return nil, err
		}
		defer func() { _ = rows.Close() }()
		var out []pair
		for rows.Next() {
			var p pair
			if err := rows.Scan(&p.k, &p.v); err != nil {
				return nil, err
			}
			out = append(out, p)
		}
		return out, rows.Err()
	}
	set, err := read(`SELECT key, value FROM settings`)
	if err != nil {
		return sc, err
	}
	for _, p := range set {
		if isSecretKey(p.k) || IsSealed(p.v) {
			try(settingWhere(p.k), p.v)
		}
	}
	creds, err := read(`SELECT name, value FROM credentials`)
	if err != nil {
		return sc, err
	}
	for _, p := range creds {
		try(credentialWhere(p.k), p.v)
	}
	servers, err := read(`SELECT id, body FROM mcp_servers`)
	if err != nil {
		return sc, err
	}
	for _, p := range servers {
		var s mcpreg.Server
		if err := json.Unmarshal([]byte(p.v), &s); err != nil {
			return sc, fmt.Errorf("mcp server %s: %w", p.k, err)
		}
		for _, part := range []struct {
			name string
			m    map[string]string
		}{{"env", s.Env}, {"headers", s.Headers}} {
			for _, k := range slices.Sorted(maps.Keys(part.m)) {
				try(mcpWhere(p.k, part.name, k), part.m[k])
			}
		}
	}
	slices.Sort(sc.broken)
	return sc, nil
}
