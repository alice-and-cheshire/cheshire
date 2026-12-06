package store

// stations.go: the station registry added in the UI or imported from CHESHIRE_STATIONS: device_id,
// name, room, sha256 of the token and the order (the UI, ListStations and Spotify walk the stations
// in it).

import (
	"context"
	"time"
)

// Station is a registry station.
type Station struct {
	DeviceID string
	Name     string
	Room     string
	// TokenHash is the sha256 of the station token, hex.
	TokenHash string
	Position  int
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Stations returns the registry in order.
func (c *Conn) Stations(ctx context.Context) ([]Station, error) {
	return queryAll(ctx, c, func(r rowScanner) (Station, error) {
		var s Station
		var created, updated int64
		err := r.Scan(&s.DeviceID, &s.Name, &s.Room, &s.TokenHash, &s.Position, &created, &updated)
		s.CreatedAt, s.UpdatedAt = fromMS(created), fromMS(updated)
		return s, err
	}, `SELECT device_id, name, room, token_hash, position, created_at, updated_at FROM stations ORDER BY position, device_id`)
}

// PutStation adds or rewrites a station.
func (c *Conn) PutStation(ctx context.Context, s Station) error {
	now := c.now()
	if s.CreatedAt.IsZero() {
		s.CreatedAt = now
	}
	_, err := c.exec(ctx, `INSERT INTO stations (device_id, name, room, token_hash, position, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (device_id) DO UPDATE SET name = excluded.name, room = excluded.room, token_hash = excluded.token_hash,
position = excluded.position, updated_at = excluded.updated_at`,
		s.DeviceID, s.Name, s.Room, s.TokenHash, s.Position, ms(s.CreatedAt), ms(now))
	return err
}

// ReplaceStations writes the whole registry at once, in list order.
func (c *Conn) ReplaceStations(ctx context.Context, list []Station) error {
	return c.atomically(ctx, func(c *Conn) error {
		if _, err := c.exec(ctx, `DELETE FROM stations`); err != nil {
			return err
		}
		for i, s := range list {
			s.Position = i
			if err := c.PutStation(ctx, s); err != nil {
				return err
			}
		}
		return nil
	})
}

// DeleteStation removes a station.
func (c *Conn) DeleteStation(ctx context.Context, deviceID string) error {
	res, err := c.exec(ctx, `DELETE FROM stations WHERE device_id = ?`, deviceID)
	if err != nil {
		return err
	}
	return affected(res, "station "+deviceID)
}
