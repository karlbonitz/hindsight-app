package main

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func build(t *testing.T, program string) []byte {
	t.Helper()
	dir := t.TempDir()
	if err := bundle(program, "0.5.1", filepath.Join("..", "..", "winres", "icon.png"), dir); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "Hindsight.zip")
	if err := zipBundle(dir, out); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestTheZipIsTheSameEveryTime(t *testing.T) {
	program := filepath.Join(t.TempDir(), "hindsight")
	if err := os.WriteFile(program, []byte("\xcf\xfa\xed\xfe fake mach-o"), 0o755); err != nil {
		t.Fatal(err)
	}
	first := build(t, program)
	if second := build(t, program); !bytes.Equal(first, second) {
		t.Fatal("two builds of the same app differ: the server couldn't check the release")
	}

	zr, err := zip.NewReader(bytes.NewReader(first), int64(len(first)))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]*zip.File{}
	for _, f := range zr.File {
		files[f.Name] = f
	}
	read := func(name string) string {
		f := files[name]
		if f == nil {
			t.Fatalf("no %s in the zip", name)
		}
		r, _ := f.Open()
		defer r.Close()
		b, _ := io.ReadAll(r)
		return string(b)
	}
	if mode := files["Hindsight.app/Contents/MacOS/Hindsight"].Mode(); mode.Perm() != 0o755 {
		t.Errorf("the program isn't executable in the zip: %v", mode)
	}
	plist := read("Hindsight.app/Contents/Info.plist")
	for _, want := range []string{"<string>0.5.1</string>", "<key>LSUIElement</key>", "<string>Hindsight</string>", bundleID} {
		if !strings.Contains(plist, want) {
			t.Errorf("Info.plist lacks %q", want)
		}
	}
	if icon := read("Hindsight.app/Contents/Resources/Hindsight.icns"); !strings.HasPrefix(icon, "icns") {
		t.Errorf("not an icns file")
	}
	if read("Hindsight.app/Contents/PkgInfo") != "APPL????" {
		t.Errorf("PkgInfo")
	}
}
