package store

// people.go: people and their voices. A person exists without a voice too (a user is linked before
// recording a voice), so the hub's voice profile is people + voiceprints: one average print per
// person, the model version and the number of utterances in it (as in internal/people/voices.go).
// A print is little-endian float32, as the station sends it. Deleting a person cascades to their
// voice, memory and schedule marks; the user loses the link.

import (
	"context"
	"database/sql"
	"encoding/binary"
	"fmt"
	"math"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/accounts"
)

// Person is a person.
type Person struct {
	ID         string
	Name       string
	Child      bool
	LastSeenAt time.Time
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// Voiceprint is a person's voice.
type Voiceprint struct {
	Model     string
	Samples   int
	Embedding []float32
	UpdatedAt time.Time
}

// PersonVoice is a person and their voice (nil means no voice).
type PersonVoice struct {
	Person
	Voice *Voiceprint
}

// encodeEmbedding turns a print into bytes (float32 LE). The same code as pcmle.Float32Bytes:
// store does not import it while Ce counts the shared layer too (gate.json, max_ce internal/store 4).
func encodeEmbedding(v []float32) []byte {
	out := make([]byte, 4*len(v))
	for i, f := range v {
		binary.LittleEndian.PutUint32(out[4*i:], math.Float32bits(f))
	}
	return out
}

// decodeEmbedding converts back; a length not divisible by 4 is an error.
func decodeEmbedding(b []byte) ([]float32, error) {
	if len(b)%4 != 0 {
		return nil, fmt.Errorf("store: voiceprint of %d bytes", len(b))
	}
	out := make([]float32, len(b)/4)
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[4*i:]))
	}
	return out, nil
}

// ListPeople returns all people with their voices, by name.
func (c *Conn) ListPeople(ctx context.Context) ([]PersonVoice, error) {
	rows, err := c.query(ctx, `SELECT p.id, p.name, p.child, p.last_seen_at, p.created_at, p.updated_at,
v.model, v.samples, v.embedding, v.updated_at
FROM people p LEFT JOIN voiceprints v ON v.person_id = p.id ORDER BY p.name, p.id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []PersonVoice
	for rows.Next() {
		var p PersonVoice
		var child int
		var seen sql.NullInt64
		var created, updated int64
		var model sql.NullString
		var samples, vUpdated sql.NullInt64
		var emb []byte
		if err := rows.Scan(&p.ID, &p.Name, &child, &seen, &created, &updated, &model, &samples, &emb, &vUpdated); err != nil {
			return nil, err
		}
		p.Child = child != 0
		p.LastSeenAt, p.CreatedAt, p.UpdatedAt = fromNullMS(seen), fromMS(created), fromMS(updated)
		if samples.Valid {
			e, err := decodeEmbedding(emb)
			if err != nil {
				return nil, fmt.Errorf("person %s: %w", p.ID, err)
			}
			p.Voice = &Voiceprint{Model: model.String, Samples: int(samples.Int64), Embedding: e, UpdatedAt: fromNullMS(vUpdated)}
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// People returns the people to link users to (auth.Backend).
func (c *Conn) People(ctx context.Context) ([]accounts.PersonRef, error) {
	rows, err := c.query(ctx, `SELECT id, name FROM people ORDER BY name, id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []accounts.PersonRef{}
	for rows.Next() {
		var p accounts.PersonRef
		if err := rows.Scan(&p.ID, &p.Name); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// PersonExists reports whether a person with this id exists.
func (c *Conn) PersonExists(ctx context.Context, id string) (bool, error) {
	var n int
	err := c.queryRow(ctx, `SELECT COUNT(*) FROM people WHERE id = ?`, id).Scan(&n)
	return n > 0, err
}

// SavePerson saves a person and their voice in one transaction: a nil voice means no voice
// (removed if there was one). last_seen_at is not touched: SetLastSeen writes it.
func (c *Conn) SavePerson(ctx context.Context, p Person, voice *Voiceprint) error {
	return c.atomically(ctx, func(c *Conn) error {
		now := c.now()
		if p.CreatedAt.IsZero() {
			p.CreatedAt = now
		}
		if p.UpdatedAt.IsZero() {
			p.UpdatedAt = now
		}
		if _, err := c.exec(ctx, `INSERT INTO people (id, name, child, last_seen_at, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (id) DO UPDATE SET name = excluded.name, child = excluded.child, updated_at = excluded.updated_at`,
			p.ID, p.Name, boolInt(p.Child), nullMS(p.LastSeenAt), ms(p.CreatedAt), ms(p.UpdatedAt)); err != nil {
			return err
		}
		if voice == nil {
			_, err := c.exec(ctx, `DELETE FROM voiceprints WHERE person_id = ?`, p.ID)
			return err
		}
		at := voice.UpdatedAt
		if at.IsZero() {
			at = p.UpdatedAt
		}
		_, err := c.exec(ctx, `INSERT INTO voiceprints (person_id, model, samples, embedding, updated_at) VALUES (?, ?, ?, ?, ?)
ON CONFLICT (person_id) DO UPDATE SET model = excluded.model, samples = excluded.samples, embedding = excluded.embedding,
updated_at = excluded.updated_at`, p.ID, voice.Model, voice.Samples, encodeEmbedding(voice.Embedding), ms(at))
		return err
	})
}

// DeletePerson forgets a person: voice, memory and marks go by cascade.
func (c *Conn) DeletePerson(ctx context.Context, id string) error {
	_, err := c.exec(ctx, `DELETE FROM people WHERE id = ?`, id)
	return err
}

// SetLastSeen records when the person was last recognised.
func (c *Conn) SetLastSeen(ctx context.Context, id string, at time.Time) error {
	_, err := c.exec(ctx, `UPDATE people SET last_seen_at = ? WHERE id = ?`, nullMS(at), id)
	return err
}
