// update_test.go: the update cycle on fakes: a local HTTP server,
// a signature with a test key (the public one is replaced through a package
// variable), the tar.gz is built in the test. No hardware and no real key needed.
package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// testBundle builds a signed bundle: an archive with files and a signature.
func testBundle(t *testing.T, files map[string]string, bad bool) (url string, sum, sig []byte, cleanup func()) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, content := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(content))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()

	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	oldKey := PublicKey
	PublicKey = pub // the test pair instead of the real one

	sumSlice := sha256.Sum256(data)
	if bad { // sign something OTHER than the archive hash: the signature must not match
		wrong := sha256.Sum256([]byte("wrong bundle"))
		sumSlice = wrong
	}
	sig = ed25519.Sign(priv, sumSlice[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(data)
	}))
	return srv.URL, sumSlice[:], sig, func() {
		srv.Close()
		PublicKey = oldKey
	}
}

func TestApplyHappyPath(t *testing.T) {
	url, sum, sig, cleanup := testBundle(t, map[string]string{
		"cheshired": "new daemon",
	}, false)
	defer cleanup()

	dir := t.TempDir()
	u := &Updater{BinDir: filepath.Join(dir, "bin"), TmpDir: filepath.Join(dir, "tmp"), Client: srvClient(url)}
	if err := u.Apply(context.Background(), "v2", url, sum, sig); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(u.BinDir, "cheshired"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new daemon" {
		t.Fatalf("on disk %q, want %q", got, "new daemon")
	}
	if info, err := os.Stat(filepath.Join(u.BinDir, "cheshired")); err != nil || info.Mode()&0o111 == 0 {
		t.Fatal("binary is not executable")
	}
}

func TestApplyBadSignature(t *testing.T) {
	url, sum, sig, cleanup := testBundle(t, map[string]string{"cheshired": "x"}, true)
	defer cleanup()
	u := &Updater{BinDir: t.TempDir(), TmpDir: t.TempDir(), Client: srvClient(url)}
	if err := u.Apply(context.Background(), "v2", url, sum, sig); err == nil {
		t.Fatal("a bad signature must be rejected")
	}
}

func TestApplyTamperedArchive(t *testing.T) {
	// The signature over the hash is correct, but the URL serves a different file:
	// the sha256 check must catch the substitution.
	url, sum, sig, cleanup := testBundle(t, map[string]string{"cheshired": "x"}, false)
	defer cleanup()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("substituted bundle"))
	}))
	defer srv.Close()
	u := &Updater{BinDir: t.TempDir(), TmpDir: t.TempDir(), Client: srvClient(url)}
	if err := u.Apply(context.Background(), "v2", srv.URL, sum, sig); err == nil {
		t.Fatal("a substituted bundle must be rejected")
	}
}

func TestApplyPathTraversal(t *testing.T) {
	// An archive with the name "../../etc/passwd" is signed honestly, but unpack
	// forbids installing such names.
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	content := "evil"
	_ = tw.WriteHeader(&tar.Header{Name: "../../evil", Mode: 0o755, Size: int64(len(content))})
	_, _ = tw.Write([]byte(content))
	_ = tw.Close()
	_ = gz.Close()

	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	oldKey := PublicKey
	PublicKey = pub
	defer func() { PublicKey = oldKey }()

	sumSlice := sha256.Sum256(buf.Bytes())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = buf.WriteTo(w)
	}))
	defer srv.Close()

	u := &Updater{BinDir: t.TempDir(), TmpDir: t.TempDir(), Client: srv.Client()}
	err := u.Apply(context.Background(), "v2", srv.URL, sumSlice[:], ed25519.Sign(priv, sumSlice[:]))
	if err == nil {
		t.Fatal("a path with a directory must be rejected")
	}
}

// srvClient is a client that follows no redirects and does not go to the network.
func srvClient(url string) *http.Client { return &http.Client{} }

// installVersion installs a bundle with the given content.
func installVersion(t *testing.T, u *Updater, version string, files map[string]string) {
	t.Helper()
	url, sum, sig, cleanup := testBundle(t, files, false)
	defer cleanup()
	if err := u.Apply(context.Background(), version, url, sum, sig); err != nil {
		t.Fatalf("Apply %s: %v", version, err)
	}
}

func newTestUpdater(t *testing.T, current map[string]string) *Updater {
	t.Helper()
	dir := t.TempDir()
	u := &Updater{BinDir: filepath.Join(dir, "bin"), TmpDir: filepath.Join(dir, "tmp"), Client: http.DefaultClient}
	if err := os.MkdirAll(u.BinDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range current {
		if err := os.WriteFile(filepath.Join(u.BinDir, name), []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return u
}

func binContent(t *testing.T, u *Updater, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(u.BinDir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The new version crashes at start: the launcher restarts it again and again, and on the fourth
// start the old binaries come back.
func TestCrashLoopRollsBack(t *testing.T) {
	u := newTestUpdater(t, map[string]string{"cheshired": "old", "cheshire-audiod": "old audio"})
	installVersion(t, u, "v2", map[string]string{"cheshired": "new", "cheshire-audiod": "new audio", "cheshire-logrotated": "new log"})
	if binContent(t, u, "cheshired") != "new" {
		t.Fatal("the new version did not install")
	}
	for boot := 1; boot <= maxBoots; boot++ {
		version, pending, err := u.BootCheck()
		if err != nil || !pending || version != "v2" {
			t.Fatalf("start %d: %q %v %v", boot, version, pending, err)
		}
	}
	if _, _, err := u.BootCheck(); !errors.Is(err, ErrRolledBack) {
		t.Fatalf("rollback did not work: %v", err)
	}
	if binContent(t, u, "cheshired") != "old" || binContent(t, u, "cheshire-audiod") != "old audio" {
		t.Fatal("the old binaries did not come back")
	}
	// the trial is over, the next start is a normal one
	if _, pending, err := u.BootCheck(); pending || err != nil {
		t.Fatalf("after rollback: %v %v", pending, err)
	}
}

// A rolled-back version is not installed again right away: the hub offers it every 5 minutes, and
// the speaker would go round in circles.
func TestRejectedVersionIsNotReinstalled(t *testing.T) {
	u := newTestUpdater(t, map[string]string{"cheshired": "old"})
	installVersion(t, u, "v2", map[string]string{"cheshired": "new"})
	if err := u.Rollback(); err != nil {
		t.Fatal(err)
	}
	url, sum, sig, cleanup := testBundle(t, map[string]string{"cheshired": "new"}, false)
	defer cleanup()
	if err := u.Apply(context.Background(), "v2", url, sum, sig); !errors.Is(err, ErrRejected) {
		t.Fatalf("rejected version: %v", err)
	}
	if binContent(t, u, "cheshired") != "old" {
		t.Fatal("the rejected version got installed")
	}
	// the next release is welcome
	installVersion(t, u, "v3", map[string]string{"cheshired": "fixed"})
	if binContent(t, u, "cheshired") != "fixed" {
		t.Fatal("the new version did not install")
	}
}

func TestConfirmEndsTrial(t *testing.T) {
	u := newTestUpdater(t, map[string]string{"cheshired": "old"})
	installVersion(t, u, "v2", map[string]string{"cheshired": "new"})
	if err := u.Confirm(); err != nil {
		t.Fatal(err)
	}
	if _, pending, err := u.BootCheck(); pending || err != nil {
		t.Fatalf("after confirmation: %v %v", pending, err)
	}
	if _, err := os.Stat(filepath.Join(u.BinDir, prevDir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the previous version was not removed: %v", err)
	}
	if err := u.Rollback(); err == nil {
		t.Fatal("rollback after confirmation")
	}
}

// Two updates in a row without confirmation: the rollback goes to the verified version.
func TestRollbackReturnsToLastConfirmed(t *testing.T) {
	u := newTestUpdater(t, map[string]string{"cheshired": "verified"})
	installVersion(t, u, "v2", map[string]string{"cheshired": "second"})
	installVersion(t, u, "v3", map[string]string{"cheshired": "third"})
	if err := u.Rollback(); err != nil {
		t.Fatal(err)
	}
	if got := binContent(t, u, "cheshired"); got != "verified" {
		t.Fatalf("rolled back to %q", got)
	}
}

// A broken archive does not leave half of the new binaries next to half of the old ones.
func TestBrokenBundleLeavesBinariesIntact(t *testing.T) {
	u := newTestUpdater(t, map[string]string{"cheshired": "old"})
	url, sum, sig, cleanup := testBundle(t, map[string]string{"cheshired": "new", "a/b": "name with a directory"}, false)
	defer cleanup()
	if err := u.Apply(context.Background(), "v2", url, sum, sig); err == nil {
		t.Fatal("a broken bundle got installed")
	}
	if binContent(t, u, "cheshired") != "old" {
		t.Fatal("the binary was replaced by a broken bundle")
	}
	if _, pending, _ := u.BootCheck(); pending {
		t.Fatal("a broken bundle is on trial")
	}
}

// AppleDouble files from tar on macOS do not end up in bin.
func TestAppleDoubleIsSkipped(t *testing.T) {
	u := newTestUpdater(t, map[string]string{"cheshired": "old"})
	installVersion(t, u, "v2", map[string]string{"cheshired": "new", "._cheshired": "junk"})
	if _, err := os.Stat(filepath.Join(u.BinDir, "._cheshired")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("junk in bin: %v", err)
	}
}

// The previous binaries are set aside with a link, not a copy: space on the Mini's /data is not doubled,
// and after the install .prev holds exactly the old content; the bundle is deleted.
func TestPreviousIsHardLinkAndBundleRemoved(t *testing.T) {
	url, sum, sig, cleanup := testBundle(t, map[string]string{"cheshired": "new"}, false)
	defer cleanup()
	u := newTestUpdater(t, map[string]string{"cheshired": "old"})
	u.Client = srvClient(url)
	before, err := os.Stat(filepath.Join(u.BinDir, "cheshired"))
	if err != nil {
		t.Fatal(err)
	}
	if err := u.Apply(context.Background(), "v2", url, sum, sig); err != nil {
		t.Fatal(err)
	}
	prev := filepath.Join(u.BinDir, prevDir, "cheshired")
	if b, err := os.ReadFile(prev); err != nil || string(b) != "old" {
		t.Fatalf(".prev = %q, %v; want old", b, err)
	}
	after, err := os.Stat(prev)
	if err != nil || !os.SameFile(before, after) {
		t.Fatal(".prev is not the same inode: copied instead of linked")
	}
	if binContent(t, u, "cheshired") != "new" {
		t.Fatal("the new binary is not in place")
	}
	if _, err := os.Stat(filepath.Join(u.TmpDir, "bundle.tar.gz")); !os.IsNotExist(err) {
		t.Fatalf("bundle left behind: %v", err)
	}
}
