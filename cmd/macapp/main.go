// macapp builds the Hindsight.app bundle for macOS and zips it, byte for byte the same every time
// (the server rebuilds releases and compares them with the signed manifest).
//
//	go run ./cmd/macapp bundle <program> <version> <icon.png> <dir>   writes <dir>/Hindsight.app
//	go run ./cmd/macapp zip <dir> <out.zip>                            zips <dir>/Hindsight.app
//
// Between the two steps, build.sh ad-hoc signs the bundle (rcodesign), so macOS can offer
// "Open Anyway" for it instead of calling it damaged.
package main

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	bundleName = "Hindsight.app"
	bundleID   = "com.fragfestgaming.hindsight"
	executable = "Hindsight"
)

// infoPlist: a background app (LSUIElement: no Dock icon or menu bar; its window is a page in the
// browser, and opening the app again shows it).
func infoPlist(version string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleDevelopmentRegion</key>
	<string>en</string>
	<key>CFBundleDisplayName</key>
	<string>Hindsight</string>
	<key>CFBundleExecutable</key>
	<string>` + executable + `</string>
	<key>CFBundleIconFile</key>
	<string>Hindsight</string>
	<key>CFBundleIdentifier</key>
	<string>` + bundleID + `</string>
	<key>CFBundleInfoDictionaryVersion</key>
	<string>6.0</string>
	<key>CFBundleName</key>
	<string>Hindsight</string>
	<key>CFBundlePackageType</key>
	<string>APPL</string>
	<key>CFBundleShortVersionString</key>
	<string>` + version + `</string>
	<key>CFBundleVersion</key>
	<string>` + version + `</string>
	<key>LSMinimumSystemVersion</key>
	<string>12.0</string>
	<key>LSUIElement</key>
	<true/>
	<key>NSHighResolutionCapable</key>
	<true/>
	<key>NSHumanReadableCopyright</key>
	<string>Hindsight for WoW Forever. https://hindsight.fragfestgaming.com</string>
</dict>
</plist>
`
}

// shrink halves an image (box filter), for the smaller icon sizes.
func shrink(src image.Image) image.Image {
	b := src.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx()/2, b.Dy()/2))
	for y := 0; y < b.Dy()/2; y++ {
		for x := 0; x < b.Dx()/2; x++ {
			var r, g, bl, a uint32
			for dy := 0; dy < 2; dy++ {
				for dx := 0; dx < 2; dx++ {
					c := color.NRGBAModel.Convert(src.At(b.Min.X+2*x+dx, b.Min.Y+2*y+dy)).(color.NRGBA)
					r, g, bl, a = r+uint32(c.R), g+uint32(c.G), bl+uint32(c.B), a+uint32(c.A)
				}
			}
			dst.SetNRGBA(x, y, color.NRGBA{uint8(r / 4), uint8(g / 4), uint8(bl / 4), uint8(a / 4)})
		}
	}
	return dst
}

// icns wraps PNGs in Apple's icon format: "icns", the total length, then (type, length, data)
// entries. ic08 is 256 px, ic07 128 px, ic14 is 512 px for 256@2x (we have 256 at most).
func icns(icon image.Image) ([]byte, error) {
	type entry struct {
		kind string
		img  image.Image
	}
	small := shrink(icon)
	entries := []entry{{"ic07", small}, {"ic08", icon}, {"ic13", icon}}
	var body bytes.Buffer
	for _, e := range entries {
		var p bytes.Buffer
		if err := png.Encode(&p, e.img); err != nil {
			return nil, err
		}
		body.WriteString(e.kind)
		_ = binary.Write(&body, binary.BigEndian, uint32(8+p.Len()))
		body.Write(p.Bytes())
	}
	var out bytes.Buffer
	out.WriteString("icns")
	_ = binary.Write(&out, binary.BigEndian, uint32(8+body.Len()))
	out.Write(body.Bytes())
	return out.Bytes(), nil
}

func bundle(program, version, iconPath, dir string) error {
	app := filepath.Join(dir, bundleName)
	if err := os.RemoveAll(app); err != nil {
		return err
	}
	for _, d := range []string{"MacOS", "Resources"} {
		if err := os.MkdirAll(filepath.Join(app, "Contents", d), 0o755); err != nil {
			return err
		}
	}
	bin, err := os.ReadFile(program)
	if err != nil {
		return err
	}
	f, err := os.Open(iconPath)
	if err != nil {
		return err
	}
	icon, err := png.Decode(f)
	f.Close()
	if err != nil {
		return fmt.Errorf("%s: %w", iconPath, err)
	}
	iconData, err := icns(icon)
	if err != nil {
		return err
	}
	files := []struct {
		path string
		data []byte
		mode os.FileMode
	}{
		{"Contents/Info.plist", []byte(infoPlist(version)), 0o644},
		{"Contents/PkgInfo", []byte("APPL????"), 0o644},
		{"Contents/MacOS/" + executable, bin, 0o755},
		{"Contents/Resources/Hindsight.icns", iconData, 0o644},
	}
	for _, file := range files {
		if err := os.WriteFile(filepath.Join(app, filepath.FromSlash(file.path)), file.data, file.mode); err != nil {
			return err
		}
	}
	return nil
}

// zipBundle writes <dir>/Hindsight.app into a zip with fixed times and Unix permissions, in a
// fixed order: the same input always gives the same bytes. macOS keeps the permissions on unzip.
func zipBundle(dir, out string) error {
	root := filepath.Join(dir, bundleName)
	var paths []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		paths = append(paths, path)
		return nil
	})
	if err != nil {
		return err
	}
	sort.Strings(paths)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	stamp := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		name := filepath.ToSlash(rel)
		h := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: stamp}
		if info.IsDir() {
			h.Name += "/"
			h.Method = zip.Store
			h.SetMode(fs.ModeDir | 0o755)
		} else if info.Mode()&0o111 != 0 || strings.Contains(name, "/Contents/MacOS/") {
			h.SetMode(0o755)
		} else {
			h.SetMode(0o644)
		}
		w, err := zw.CreateHeader(h)
		if err != nil {
			return err
		}
		if info.IsDir() {
			continue
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		_, err = io.Copy(w, f)
		f.Close()
		if err != nil {
			return err
		}
	}
	if err := zw.Close(); err != nil {
		return err
	}
	return os.WriteFile(out, buf.Bytes(), 0o644)
}

func main() {
	var err error
	switch {
	case len(os.Args) == 6 && os.Args[1] == "bundle":
		err = bundle(os.Args[2], os.Args[3], os.Args[4], os.Args[5])
	case len(os.Args) == 4 && os.Args[1] == "zip":
		err = zipBundle(os.Args[2], os.Args[3])
	default:
		err = fmt.Errorf("usage: macapp bundle <program> <version> <icon.png> <dir> | macapp zip <dir> <out.zip>")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "macapp:", err)
		os.Exit(1)
	}
}
