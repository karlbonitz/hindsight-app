package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func signRelease(t *testing.T, priv ed25519.PrivateKey, version string, files map[string]string) Release {
	t.Helper()
	r := Release{Version: version, Files: files}
	r.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(priv, r.SignedText()))
	return r
}

func testKey(t *testing.T) (string, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(pub), priv
}

func TestReleaseSignatures(t *testing.T) {
	pub, priv := testKey(t)
	r := signRelease(t, priv, "0.4.0", map[string]string{"HindsightUploader.exe": "ab12"})
	if err := r.Verify(pub); err != nil {
		t.Fatalf("a good signature must verify: %v", err)
	}
	tampered := r
	tampered.Version = "9.9.9"
	if tampered.Verify(pub) == nil {
		t.Fatal("a changed version must not verify")
	}
	tampered = r
	tampered.Files = map[string]string{"HindsightUploader.exe": "ff00"}
	if tampered.Verify(pub) == nil {
		t.Fatal("a changed file hash must not verify")
	}
	otherPub, _ := testKey(t)
	if r.Verify(otherPub) == nil {
		t.Fatal("another key must not verify")
	}
	if r.Verify("not base64!") == nil {
		t.Fatal("a broken key must not verify")
	}
	if len(releasePublicKey) < 40 {
		t.Fatal("the release public key isn't built in")
	}
}

func TestNewerVersion(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"0.3.0", "0.2.0", true}, {"0.10.0", "0.9.9", true}, {"1.0", "0.99.99", true},
		{"0.2.0", "0.2.0", false}, {"0.2.0", "0.3.0", false}, {"0.3", "0.3.0", false},
		{"0.3.1", "dev", false}, {"dev", "0.1.0", false},
	}
	for _, c := range cases {
		if got := newerVersion(c.a, c.b); got != c.want {
			t.Errorf("newerVersion(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

// A fake server offering one release; the "new program" is just some bytes.
func updateServer(t *testing.T, release Release, file []byte, downloads *int) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/uploader/release", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(release)
	})
	mux.HandleFunc("GET /download/{name}", func(w http.ResponseWriter, r *http.Request) {
		*downloads++
		_, _ = w.Write(file)
	})
	return httptest.NewServer(mux)
}

func withVersion(t *testing.T, v string) {
	t.Helper()
	old := version
	version = v
	t.Cleanup(func() { version = old })
}

func fakeExe(t *testing.T) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), assetName())
	if err := os.WriteFile(exe, []byte("old program"), 0o755); err != nil {
		t.Fatal(err)
	}
	return exe
}

func TestUpdateInstallsAVerifiedNewerRelease(t *testing.T) {
	withVersion(t, "0.3.0")
	pub, priv := testKey(t)
	newProgram := []byte("new program, version 0.4.0")
	sum := sha256.Sum256(newProgram)
	release := signRelease(t, priv, "0.4.0", map[string]string{assetName(): hex.EncodeToString(sum[:])})
	downloads := 0
	srv := updateServer(t, release, newProgram, &downloads)
	defer srv.Close()
	exe := fakeExe(t)
	u := &Updater{client: NewClient(srv.URL), publicKey: pub, exe: exe, log: log.New(io.Discard, "", 0)}

	got, err := u.Check(context.Background())
	if err != nil || got != "0.4.0" {
		t.Fatalf("Check = %q, %v", got, err)
	}
	if b, _ := os.ReadFile(exe); string(b) != string(newProgram) {
		t.Fatalf("the new version isn't in place: %q", b)
	}
	if b, _ := os.ReadFile(exe + ".old"); string(b) != "old program" {
		t.Fatalf("the old version should be kept aside until the next start: %q", b)
	}
	if _, err := os.Stat(exe + ".new"); !os.IsNotExist(err) {
		t.Fatal("no .new file should be left behind")
	}
}

func TestUpdateRefusesAMismatchedDownload(t *testing.T) {
	withVersion(t, "0.3.0")
	pub, priv := testKey(t)
	release := signRelease(t, priv, "0.4.0", map[string]string{assetName(): hex.EncodeToString(make([]byte, 32))})
	downloads := 0
	srv := updateServer(t, release, []byte("something else entirely"), &downloads)
	defer srv.Close()
	exe := fakeExe(t)
	u := &Updater{client: NewClient(srv.URL), publicKey: pub, exe: exe, log: log.New(io.Discard, "", 0)}
	if _, err := u.Check(context.Background()); err == nil {
		t.Fatal("a download that doesn't match the signed hash must be refused")
	}
	if b, _ := os.ReadFile(exe); string(b) != "old program" {
		t.Fatal("the current version must stay untouched")
	}
	if _, err := os.Stat(exe + ".new"); !os.IsNotExist(err) {
		t.Fatal("the bad download must be deleted")
	}
}

func TestUpdateNeverDownloadsAForgedRelease(t *testing.T) {
	withVersion(t, "0.3.0")
	pub, _ := testKey(t)
	_, attackerKey := testKey(t)
	evil := []byte("malware")
	sum := sha256.Sum256(evil)
	release := signRelease(t, attackerKey, "9.0.0", map[string]string{assetName(): hex.EncodeToString(sum[:])})
	downloads := 0
	srv := updateServer(t, release, evil, &downloads)
	defer srv.Close()
	exe := fakeExe(t)
	u := &Updater{client: NewClient(srv.URL), publicKey: pub, exe: exe, log: log.New(io.Discard, "", 0)}
	if _, err := u.Check(context.Background()); err == nil {
		t.Fatal("a release signed with another key must be refused")
	}
	if downloads != 0 {
		t.Fatal("nothing may be downloaded before the signature checks out")
	}
}

func TestUpdateSkipsSameOrOlderVersions(t *testing.T) {
	withVersion(t, "0.3.0")
	pub, priv := testKey(t)
	release := signRelease(t, priv, "0.3.0", map[string]string{assetName(): "00"})
	downloads := 0
	srv := updateServer(t, release, nil, &downloads)
	defer srv.Close()
	u := &Updater{client: NewClient(srv.URL), publicKey: pub, exe: fakeExe(t), log: log.New(io.Discard, "", 0)}
	if _, err := u.Check(context.Background()); !errors.Is(err, ErrUpToDate) || downloads != 0 {
		t.Fatalf("same version: %v, %d downloads", err, downloads)
	}
}

func TestDevBuildsNeverUpdate(t *testing.T) {
	withVersion(t, "dev")
	pub, priv := testKey(t)
	release := signRelease(t, priv, "99.0.0", map[string]string{assetName(): "00"})
	downloads := 0
	srv := updateServer(t, release, nil, &downloads)
	defer srv.Close()
	u := &Updater{client: NewClient(srv.URL), publicKey: pub, exe: fakeExe(t), log: log.New(io.Discard, "", 0)}
	if _, err := u.Check(context.Background()); !errors.Is(err, ErrUpToDate) || downloads != 0 {
		t.Fatalf("dev build: %v", err)
	}
}
