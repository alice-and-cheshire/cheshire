package store

// owners.go: who set a timer, alarm or reminder (internal/people/owners.go). There are few marks
// (dozens), and the hub writes them all at once: this keeps the database equal to memory simply.

import (
	"context"
	"time"
)

// ScheduleOwner is a schedule mark.
type ScheduleOwner struct {
	DeviceID   string
	ScheduleID string
	PersonID   string
	Kind       string
	Deadline   time.Time
	SetAt      time.Time
}

// ScheduleOwners returns all marks.
func (c *Conn) ScheduleOwners(ctx context.Context) ([]ScheduleOwner, error) {
	return queryAll(ctx, c, func(r rowScanner) (ScheduleOwner, error) {
		var o ScheduleOwner
		var deadline, set int64
		err := r.Scan(&o.DeviceID, &o.ScheduleID, &o.PersonID, &o.Kind, &deadline, &set)
		o.Deadline, o.SetAt = fromMS(deadline), fromMS(set)
		return o, err
	}, `SELECT device_id, schedule_id, person_id, kind, deadline, set_at FROM schedule_owners ORDER BY device_id, schedule_id`)
}

// ReplaceScheduleOwners writes all marks at once. A mark of a person who no longer exists
// (forgotten while a turn ran) is skipped silently: otherwise the foreign key would fail the whole write.
func (c *Conn) ReplaceScheduleOwners(ctx context.Context, owners []ScheduleOwner) error {
	return c.atomically(ctx, func(c *Conn) error {
		if _, err := c.exec(ctx, `DELETE FROM schedule_owners`); err != nil {
			return err
		}
		for _, o := range owners {
			if _, err := c.exec(ctx, `INSERT INTO schedule_owners (device_id, schedule_id, person_id, kind, deadline, set_at)
SELECT ?, ?, ?, ?, ?, ? WHERE EXISTS (SELECT 1 FROM people WHERE id = ?)`,
				o.DeviceID, o.ScheduleID, o.PersonID, o.Kind, ms(o.Deadline), ms(o.SetAt), o.PersonID); err != nil {
				return err
			}
		}
		return nil
	})
}
