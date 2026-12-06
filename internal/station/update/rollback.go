// rollback.go: rolling back an update (design §4.7). The signature guarantees the bundle is ours,
// but not that it works: the launcher restarts a crashing binary forever, and the only way back
// for the speaker would be ssh.
//
// While the new version is on trial, the previous binaries (.prev) and a marker (.pending) sit next to it.
// cheshired counts starts at boot (BootCheck), and after running long enough it
// confirms the install (Confirm). If it crashes at start or does not get healthy in time,
// the old binaries go back in place and the version is marked rejected, so the hub does not
// install it again right away.
package update

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/fsx"
)

const (
	// ConfirmAfter is how long the new version must run without a break.
	ConfirmAfter = time.Minute
	// ConfirmTimeout is how much time it gets for that in total.
	ConfirmTimeout = 5 * time.Minute

	// maxBoots is the number of starts on trial; the launcher restarts every ~30 s.
	maxBoots = 3
	// rejectFor is how long a rolled-back version is not installed again: the cause may
	// lie elsewhere (the hub went down), and it gets a new chance without a new release.
	rejectFor = 6 * time.Hour

	prevDir      = ".prev"
	pendingFile  = ".pending"
	rejectedFile = ".rejected"
)

var (
	// ErrRolledBack: the rollback was done at start: the process should exit, the launcher brings up
	// the previous version.
	ErrRolledBack = errors.New("update: version rolled back")
	// ErrRejected: this version was rolled back recently and is not installed for now.
	ErrRejected = errors.New("update: version was rolled back recently")
)

// pendingState is an update on trial.
type pendingState struct {
	Version string    `json:"version"`
	Boots   int       `json:"boots"`
	Since   time.Time `json:"since"`
}

type rejectedState struct {
	Version string    `json:"version"`
	At      time.Time `json:"at"`
}

func (u *Updater) path(name string) string { return filepath.Join(u.BinDir, name) }

func (u *Updater) readPending() (pendingState, bool) {
	var st pendingState
	b, err := os.ReadFile(u.path(pendingFile))
	if err != nil || json.Unmarshal(b, &st) != nil {
		return pendingState{}, false
	}
	return st, true
}

func (u *Updater) writeJSON(name string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	// To the disk: the .pending marker counts starts on trial, and if it were empty after a pulled plug
	// it would look like "no trial", and an unverified version would stay forever.
	return fsx.WriteFileAtomic(u.path(name), b)
}

// keepPrevious sets the current binaries aside and writes the marker. If the previous update is not
// confirmed yet, .prev keeps what was there before it: the rollback must go to
// a verified version, not an unverified one.
func (u *Updater) keepPrevious(names []string, version string) error {
	if _, pending := u.readPending(); !pending {
		dir := u.path(prevDir)
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		for _, name := range names {
			if err := linkOrCopy(u.path(name), filepath.Join(dir, name)); err != nil {
				if errors.Is(err, os.ErrNotExist) {
					continue // a new binary: nothing to roll back
				}
				return err
			}
		}
	}
	return u.writeJSON(pendingFile, pendingState{Version: version, Since: time.Now()})
}

// linkOrCopy sets a binary aside with a hard link: the install replaces the file with rename
// (a new inode), and the old inode lives on under .prev without taking space. A copy
// doubled the binaries on the Mini's /data (89 MB in total): on 2026-11-29 an update did not fit
// ("no space left on device" three attempts in a row). The link only breaks if
// the binary is rewritten in place (cat > bin/…); the Makefile goes through .new and mv.
// Where links are not supported, it copies.
func linkOrCopy(src, dst string) error {
	_ = os.Remove(dst)
	if err := os.Link(src, dst); err == nil {
		return nil
	}
	return copyFile(src, dst)
}

// copyFile is a full copy: the fallback of linkOrCopy and the restore on rollback.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return syncClose(out)
}

// syncClose: the file must survive a power cut: whether the speaker comes up without ssh
// depends on the binaries.
func syncClose(f *os.File) error {
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// BootCheck is called at cheshired start: it counts the starts of a version on trial.
// pending means a trial is running and the version is known; ErrRolledBack means too many starts,
// the rollback is already done.
func (u *Updater) BootCheck() (version string, pending bool, err error) {
	st, ok := u.readPending()
	if !ok {
		return "", false, nil
	}
	st.Boots++
	if st.Boots > maxBoots {
		if err := u.Rollback(); err != nil {
			return st.Version, true, fmt.Errorf("rollback: %w", err)
		}
		return st.Version, false, ErrRolledBack
	}
	return st.Version, true, u.writeJSON(pendingFile, st)
}

// Confirm: the new version works, the previous one is no longer needed.
func (u *Updater) Confirm() error {
	if err := os.Remove(u.path(pendingFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.RemoveAll(u.path(prevDir))
}

// Rollback restores the previous binaries and marks the version rejected. Restarting is up to
// the caller.
func (u *Updater) Rollback() error {
	st, ok := u.readPending()
	if !ok {
		return errors.New("no update on trial")
	}
	dir := u.path(prevDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		// An empty copy (power lost during install) is worse than any version.
		if info, err := e.Info(); err != nil || info.Size() == 0 {
			continue
		}
		if err := os.Rename(filepath.Join(dir, e.Name()), u.path(e.Name())); err != nil {
			return err
		}
	}
	if err := u.writeJSON(rejectedFile, rejectedState{Version: st.Version, At: time.Now()}); err != nil {
		return err
	}
	if err := os.Remove(u.path(pendingFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.RemoveAll(dir)
}

func (u *Updater) readRejected() (rejectedState, bool) {
	var st rejectedState
	b, err := os.ReadFile(u.path(rejectedFile))
	if err != nil || json.Unmarshal(b, &st) != nil {
		return rejectedState{}, false
	}
	return st, true
}

// rejected reports whether this version was rolled back recently.
func (u *Updater) rejected(version string) bool {
	st, ok := u.readRejected()
	return ok && st.Version == version && time.Since(st.At) < rejectFor
}
