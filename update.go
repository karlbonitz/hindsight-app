package main

// Auto-update. The server offers a release manifest: a version, the SHA-256 of each platform's
// file, and an Ed25519 signature made with the release key, which lives on the developer's
// machine and never on the server. The uploader only installs an update whose manifest verifies
// against the public key built into it, whose version is newer, and whose download matches the
// signed SHA-256. A compromised server can't push its own program.
//
// Installing: a running program can't be overwritten on Windows, but it can be renamed. So the new
// file is downloaded next to the current one, the current one is renamed to .old, the new one takes
// its name, the new version starts, and this one exits. The next start deletes the .old file.

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

// releasePublicKey verifies release manifests (base64 Ed25519). The matching private key is kept
// by the developer (scripts/release.sh) and is never committed or put on the server.
const releasePublicKey = "w0nvznbykt70TiU9xdzlbkLYOPt9ZKGvnQF3IxOECOc="

// Release is the signed manifest the server serves at /api/v1/uploader/release.
type Release struct {
	Version   string            `json:"version"`
	Files     map[string]string `json:"files"` // file name -> lowercase hex SHA-256
	Signature string            `json:"signature"`
}

// SignedText is exactly what the signature covers.
func (r Release) SignedText() []byte {
	names := make([]string, 0, len(r.Files))
	for n := range r.Files {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteString("hindsight-uploader-release-v1\n")
	b.WriteString(r.Version + "\n")
	for _, n := range names {
		b.WriteString(n + " " + strings.ToLower(r.Files[n]) + "\n")
	}
	return []byte(b.String())
}

func (r Release) Verify(publicKey string) error {
	key, err := base64.StdEncoding.DecodeString(publicKey)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return errors.New("no valid release key built into this uploader")
	}
	sig, err := base64.StdEncoding.DecodeString(r.Signature)
	if err != nil || !ed25519.Verify(ed25519.PublicKey(key), r.SignedText(), sig) {
		return errors.New("release signature doesn't verify")
	}
	return nil
}

// newerVersion reports whether a is a higher dotted version than b ("0.10.0" > "0.9.3").
// "dev" builds never update and are never offered.
func newerVersion(a, b string) bool {
	if a == "dev" || b == "dev" {
		return false
	}
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < max(len(pa), len(pb)); i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x != y {
			return x > y
		}
	}
	return false
}

// assetName is this platform's file in the release.
func assetName() string {
	switch {
	case runtime.GOOS == "windows":
		return "HindsightUploader.exe"
	case runtime.GOOS == "darwin" && runtime.GOARCH == "arm64":
		return "hindsight-uploader-macos-arm64"
	case runtime.GOOS == "darwin":
		return "hindsight-uploader-macos-intel"
	default:
		return "hindsight-uploader-linux-amd64"
	}
}

func (c *Client) LatestRelease(ctx context.Context) (*Release, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/api/v1/uploader/release", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.ua)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil // no verified release offered right now
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("release check failed: HTTP %d", resp.StatusCode)
	}
	var r Release
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&r); err != nil {
		return nil, fmt.Errorf("release check: unreadable answer: %w", err)
	}
	return &r, nil
}

// download writes a release file to path and checks it against the signed SHA-256.
func (c *Client) download(ctx context.Context, name, wantSHA, path string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/download/"+name, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", c.ua)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download failed: HTTP %d", resp.StatusCode)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, 128<<20))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && hex.EncodeToString(h.Sum(nil)) != strings.ToLower(wantSHA) {
		err = errors.New("the downloaded update doesn't match its signed SHA-256")
	}
	if err != nil {
		os.Remove(path)
	}
	return err
}

// swapIn replaces exe with newFile, keeping the old one as exe.old. Undoes itself on failure.
func swapIn(exe, newFile string) error {
	old := exe + ".old"
	os.Remove(old)
	if err := os.Rename(exe, old); err != nil {
		return fmt.Errorf("moving the current version aside: %w", err)
	}
	if err := os.Rename(newFile, exe); err != nil {
		_ = os.Rename(old, exe)
		return fmt.Errorf("putting the new version in place: %w", err)
	}
	return nil
}

// cleanupOldVersion removes what a previous update left behind (best effort: it may still be exiting).
func cleanupOldVersion() {
	if exe, err := os.Executable(); err == nil {
		os.Remove(exe + ".old")
		os.Remove(exe + ".new")
	}
}

// Updater checks for and installs updates. Restart starts the installed version and exits this one.
type Updater struct {
	client    *Client
	publicKey string
	exe       string // this program's path
	log       interface{ Printf(string, ...any) }
	Restart   func(exe string) error
}

var ErrUpToDate = errors.New("up to date")

// Check installs a newer verified release if there is one, and returns its version.
func (u *Updater) Check(ctx context.Context) (string, error) {
	r, err := u.client.LatestRelease(ctx)
	if err != nil {
		return "", err
	}
	if r == nil || !newerVersion(r.Version, version) {
		return "", ErrUpToDate
	}
	if err := r.Verify(u.publicKey); err != nil {
		return "", err
	}
	name := assetName()
	want, ok := r.Files[name]
	if !ok {
		return "", fmt.Errorf("release %s has no %s", r.Version, name)
	}
	newFile := u.exe + ".new"
	if err := u.client.download(ctx, name, want, newFile); err != nil {
		return "", err
	}
	if err := swapIn(u.exe, newFile); err != nil {
		os.Remove(newFile)
		return "", err
	}
	u.log.Printf("updated %s -> %s", version, r.Version)
	return r.Version, nil
}

func newUpdater(client *Client, logger interface{ Printf(string, ...any) }) (*Updater, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return &Updater{client: client, publicKey: releasePublicKey, exe: exe, log: logger}, nil
}
