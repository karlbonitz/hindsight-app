// The release tool, run on the developer's machine (scripts/release.sh), never on the server.
//
//	go run ./cmd/release keygen <key file>                      make the release key pair
//	go run ./cmd/release sign <key file> <version> <dist dir> <out.json>   sign a release manifest
//
// The private key file stays outside the repository. Its public half goes into update.go.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// The same text update.go verifies.
func signedText(version string, files map[string]string) []byte {
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteString("hindsight-uploader-release-v1\n")
	b.WriteString(version + "\n")
	for _, n := range names {
		b.WriteString(n + " " + files[n] + "\n")
	}
	return []byte(b.String())
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}

func main() {
	if len(os.Args) < 3 {
		fail("usage: release keygen <key file> | release sign <key file> <version> <dist dir> <out.json>")
	}
	switch os.Args[1] {
	case "keygen":
		path := os.Args[2]
		if _, err := os.Stat(path); err == nil {
			fail("%s already exists: not overwriting a release key", path)
		}
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			fail("%v", err)
		}
		if err := os.WriteFile(path, []byte(base64.StdEncoding.EncodeToString(priv)+"\n"), 0o600); err != nil {
			fail("%v", err)
		}
		fmt.Println(base64.StdEncoding.EncodeToString(pub))
	case "sign":
		if len(os.Args) != 6 {
			fail("usage: release sign <key file> <version> <dist dir> <out.json>")
		}
		raw, err := os.ReadFile(os.Args[2])
		if err != nil {
			fail("%v", err)
		}
		key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
		if err != nil || len(key) != ed25519.PrivateKeySize {
			fail("not a release key: %s", os.Args[2])
		}
		version, dist := os.Args[3], os.Args[4]
		files := map[string]string{}
		for _, name := range []string{"HindsightUploader.exe", "hindsight-uploader-macos-arm64", "hindsight-uploader-macos-intel", "hindsight-uploader-linux-amd64"} {
			f, err := os.Open(filepath.Join(dist, name))
			if err != nil {
				fail("%v", err)
			}
			h := sha256.New()
			if _, err := io.Copy(h, f); err != nil {
				fail("%v", err)
			}
			f.Close()
			files[name] = hex.EncodeToString(h.Sum(nil))
		}
		sig := ed25519.Sign(ed25519.PrivateKey(key), signedText(version, files))
		out, _ := json.MarshalIndent(map[string]any{
			"version":   version,
			"files":     files,
			"signature": base64.StdEncoding.EncodeToString(sig),
		}, "", "  ")
		if err := os.WriteFile(os.Args[5], append(out, '\n'), 0o644); err != nil {
			fail("%v", err)
		}
		fmt.Printf("signed release %s (%d files) -> %s\n", version, len(files), os.Args[5])
	default:
		fail("unknown command %q", os.Args[1])
	}
}
