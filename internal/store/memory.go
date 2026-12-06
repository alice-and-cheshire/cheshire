package store

// memory.go: what a person asked to remember about themselves (internal/people/memory.go). A fact
// id ("f3") is unique within a person: facts are written as the person's whole list, as the hub keeps them.

import (
	"context"
	"strings"
	"time"
)

// Fact is one fact.
type Fact struct {
	ID        string
	Text      string
	CreatedAt time.Time
}

// AllFacts returns the facts of all people: person id → facts, oldest first.
func (c *Conn) AllFacts(ctx context.Context) (map[string][]Fact, error) {
	rows, err := c.query(ctx, `SELECT person_id, id, text, created_at FROM memory_facts`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string][]Fact{}
	for rows.Next() {
		var person string
		var f Fact
		var at int64
		if err := rows.Scan(&person, &f.ID, &f.Text, &at); err != nil {
			return nil, err
		}
		f.CreatedAt = fromMS(at)
		out[person] = append(out[person], f)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, fs := range out {
		sortFacts(fs)
	}
	return out, nil
}

// sortFacts sorts by time, then by number ("f2" before "f10").
func sortFacts(fs []Fact) {
	less := func(a, b Fact) bool {
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.Before(b.CreatedAt)
		}
		if len(a.ID) != len(b.ID) {
			return len(a.ID) < len(b.ID)
		}
		return strings.Compare(a.ID, b.ID) < 0
	}
	for i := 1; i < len(fs); i++ {
		for j := i; j > 0 && less(fs[j], fs[j-1]); j-- {
			fs[j], fs[j-1] = fs[j-1], fs[j]
		}
	}
}

// ReplaceFacts replaces a person's facts in one transaction.
func (c *Conn) ReplaceFacts(ctx context.Context, person string, facts []Fact) error {
	return c.atomically(ctx, func(c *Conn) error {
		if _, err := c.exec(ctx, `DELETE FROM memory_facts WHERE person_id = ?`, person); err != nil {
			return err
		}
		for _, f := range facts {
			if _, err := c.exec(ctx, `INSERT INTO memory_facts (person_id, id, text, created_at) VALUES (?, ?, ?, ?)`,
				person, f.ID, f.Text, ms(f.CreatedAt)); err != nil {
				return err
			}
		}
		return nil
	})
}
