// Package update updates the speaker's binaries by itself.
//
// The hub sends UpdateAvailable (version, url, sha256, ed25519), the speaker
// downloads the bundle over HTTP, checks the signature with the embedded key, atomically
// replaces the files in /data/cheshire/bin (write .new → chmod → rename)
// and restarts: cheshired exits by itself, audiod gets SIGTERM, and
// the launch.json launcher brings the tasks up with the new binaries. The speaker
// does not need a reboot.
//
// The signature covers the sha256 of the whole bundle (tar.gz) and, from the second version on, the
// version number (signature.go), so the archive content
// is trusted as a whole; the archive may only hold names without directories
// (cheshired, cheshire-audiod): a path with "/" or ".." fails the install.
//
// The previous binaries stay next to them until the new version proves it works
// (rollback.go).
package update

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// Speaker defaults; tests replace BinDir and TmpDir.
const (
	DefaultBinDir = "/data/cheshire/bin"
	DefaultTmpDir = "/data/cheshire/tmp"

	// maxBundle is the upper bound of a download: the speaker's binaries are ~20 MB,
	// with generous headroom for growth; an empty one never happens.
	maxBundle = 128 << 20
)

// ErrBadSignature: the signature did not match: the hub is compromised or
// the protocol drifted apart; the update is never installed.
var ErrBadSignature = errors.New("update: signature mismatch")

// ErrHashMismatch: the downloaded bundle does not match the sha256 from the command.
var ErrHashMismatch = errors.New("update: bundle sha256 mismatch")

// Updater applies UpdateAvailable to the local files.
type Updater struct {
	BinDir string // where to install binaries
	TmpDir string // where to download and unpack
	Client *http.Client
}

// New returns an Updater with the speaker defaults.
func New() *Updater {
	return &Updater{BinDir: DefaultBinDir, TmpDir: DefaultTmpDir, Client: &http.Client{}}
}

// Apply downloads, verifies, unpacks and installs. Returns nil
// once the files are in place; restarting is the caller's job (the Result of the
// command has to get out first).
func (u *Updater) Apply(ctx context.Context, version, url string, sum, sig []byte) error {
	bound, err := u.verifySignature(version, sum, sig)
	if err != nil {
		return err
	}
	if u.rejected(version) {
		return ErrRejected
	}
	if err := os.MkdirAll(u.TmpDir, 0o755); err != nil {
		return err
	}
	// Download into a temporary file: the hash is compared on disk,
	// without pulling the bundle into memory.
	bundlePath := filepath.Join(u.TmpDir, "bundle.tar.gz")
	if err := u.download(ctx, url, bundlePath); err != nil {
		return fmt.Errorf("download: %w", err)
	}
	got, err := fileSHA256(bundlePath)
	if err != nil {
		return err
	}
	if string(got) != string(sum) {
		return ErrHashMismatch
	}
	if err := u.install(bundlePath, version); err != nil {
		return fmt.Errorf("install: %w", err)
	}
	if bound {
		if err := u.markBound(); err != nil {
			return fmt.Errorf("signature marker: %w", err)
		}
	}
	_ = os.Remove(bundlePath)
	_ = os.Remove(filepath.Join(u.TmpDir, "bundle.tar")) // gz files of old runs
	_ = os.Remove(filepath.Join(u.TmpDir, "bundle.bin"))
	return nil
}

// download streams into a file with a size limit.
func (u *Updater) download(ctx context.Context, url, dst string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := u.Client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %s", resp.Status)
	}
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, io.LimitReader(resp.Body, maxBundle)); err != nil {
		_ = f.Close()
		return err
	}
	// A Close error on a written file means an incomplete bundle; sha256 would catch it too,
	// but with an unclear cause.
	return f.Close()
}

// install unpacks the whole bundle into temporary files, sets the previous version aside, and only
// then replaces the old files with rename (atomic; the running process lives on
// on its inode, and the launcher starts the new file after the restart). A broken unpack does not
// leave half of the new binaries next to half of the old ones.
func (u *Updater) install(bundle, version string) error {
	names, err := u.unpack(bundle)
	if err != nil {
		return err
	}
	// The bundle is no longer needed: the unpacked files sit next to it as .new. Delete it before setting
	// the old binaries aside: on the Mini's /data every 9 MB counts.
	_ = os.Remove(bundle)
	if err := u.keepPrevious(names, version); err != nil {
		return err
	}
	for _, name := range names {
		if err := os.Rename(u.newPath(name), filepath.Join(u.BinDir, name)); err != nil {
			return err
		}
	}
	return nil
}

func (u *Updater) newPath(name string) string { return filepath.Join(u.BinDir, "."+name+".new") }

// unpack extracts a tar.gz of binaries into temporary files next to the target; returns the names.
// Names have no directories; AppleDouble junk ("._cheshired") from tar on macOS is skipped:
// it piled up in bin next to the real files.
func (u *Updater) unpack(bundle string) ([]string, error) {
	f, err := os.Open(bundle)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	defer func() { _ = gz.Close() }()
	if err := os.MkdirAll(u.BinDir, 0o755); err != nil {
		return nil, err
	}
	var names []string
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return names, nil
		}
		if err != nil {
			return nil, err
		}
		if hdr.Typeflag != tar.TypeReg {
			return nil, fmt.Errorf("not a regular file in the archive: %q", hdr.Name)
		}
		if filepath.Base(hdr.Name) != hdr.Name || hdr.Name == "" {
			return nil, fmt.Errorf("forbidden name in the archive: %q", hdr.Name)
		}
		if strings.HasPrefix(hdr.Name, "._") {
			continue
		}
		if hdr.Size > maxBundle {
			return nil, fmt.Errorf("file %q is suspiciously large", hdr.Name)
		}
		tmp := u.newPath(hdr.Name)
		out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
		if err != nil {
			return nil, err
		}
		if _, err := io.Copy(out, io.LimitReader(tr, hdr.Size)); err != nil {
			_ = out.Close()
			return nil, err
		}
		if err := syncClose(out); err != nil {
			return nil, err
		}
		names = append(names, hdr.Name)
	}
}

// fileSHA256 is the hash of a file.
func fileSHA256(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return nil, err
	}
	return h.Sum(nil), nil
}
