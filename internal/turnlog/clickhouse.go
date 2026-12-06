// clickhouse.go reads the old turn log from ClickHouse over HTTP for a one-off import into the
// hub database (cheshire-hub import turns-clickhouse). The hub no longer reads ClickHouse itself:
// the log lives in its database. The records got there through the OTLP collector (OTLP logs →
// otel.cheshire_turns), the record body being a Turn as a JSON string in Body. It is one query,
// streamed, oldest first: paging by time would lose turns with the same Timestamp at a page
// boundary.
package turnlog

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
)

// DefaultClickHouseTable is the table the collector wrote the log to.
const DefaultClickHouseTable = "otel.cheshire_turns"

// reTable: the table name goes into the SQL text, so only [db.]table of letters, digits and _.
var reTable = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)?$`)

// ClickHouse is the old turn log in ClickHouse HTTP.
type ClickHouse struct {
	URL, User, Password string
	// Table defaults to otel.cheshire_turns.
	Table string
	// HTTP is the client; nil means no timeout (the whole table is read, ctx bounds it).
	HTTP *http.Client
}

// NewClickHouse returns the import source; an empty url gives nil.
func NewClickHouse(rawURL, user, password string) *ClickHouse {
	if rawURL == "" {
		return nil
	}
	return &ClickHouse{URL: strings.TrimRight(rawURL, "/"), User: user, Password: password, Table: DefaultClickHouseTable}
}

// ExportStats is what was found in the table.
type ExportStats struct {
	// Rows: rows read; Skipped: of those, not parsed (foreign body, no id).
	Rows, Skipped int
}

// Each calls fn for every record of the table, oldest first. An error from fn stops the read.
func (c *ClickHouse) Each(ctx context.Context, fn func(Turn) error) (ExportStats, error) {
	var st ExportStats
	table := c.Table
	if table == "" {
		table = DefaultClickHouseTable
	}
	if !reTable.MatchString(table) {
		return st, fmt.Errorf("clickhouse: table %q: want [database.]table", table)
	}
	query := "SELECT Body FROM " + table + " ORDER BY Timestamp FORMAT JSONEachRow"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL+"/", strings.NewReader(query))
	if err != nil {
		return st, err
	}
	if c.User != "" {
		req.Header.Set("X-ClickHouse-User", c.User)
		req.Header.Set("X-ClickHouse-Key", c.Password)
	}
	client := c.HTTP
	if client == nil {
		client = &http.Client{}
	}
	resp, err := client.Do(req)
	if err != nil {
		return st, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return st, fmt.Errorf("clickhouse: http %d: %s", resp.StatusCode, bytes.TrimSpace(msg))
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64<<10), 16<<20)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		st.Rows++
		var row struct {
			Body string `json:"Body"`
		}
		var t Turn
		if json.Unmarshal(line, &row) != nil || json.Unmarshal([]byte(row.Body), &t) != nil || t.ID == "" {
			st.Skipped++ // a foreign or broken record must not fail the whole import
			continue
		}
		if err := fn(t); err != nil {
			return st, err
		}
	}
	if err := sc.Err(); err != nil {
		return st, errors.Join(errors.New("clickhouse: read"), err)
	}
	return st, nil
}
