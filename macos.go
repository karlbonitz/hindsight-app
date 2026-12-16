package main

// Helpers for the Mac app that are plain text and paths, kept free of build tags so the tests
// check them on any system. install_darwin.go uses them.

import (
	"encoding/xml"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	macBundleName = "Hindsight.app"
	macAgentLabel = "com.fragfestgaming.hindsight" // also the bundle identifier
)

// bundleOf returns the Hindsight.app bundle a program runs from
// (…/Hindsight.app/Contents/MacOS/Hindsight), or "" for a bare program.
func bundleOf(exe string) string {
	macos := filepath.Dir(exe)
	contents := filepath.Dir(macos)
	app := filepath.Dir(contents)
	if filepath.Base(macos) == "MacOS" && filepath.Base(contents) == "Contents" && strings.HasSuffix(strings.ToLower(app), ".app") {
		return app
	}
	return ""
}

func xmlEscape(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// launchAgentPlist starts exe in the background (no window) when you log in.
func launchAgentPlist(exe string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + macAgentLabel + `</string>
	<key>ProgramArguments</key>
	<array>
		<string>` + xmlEscape(exe) + `</string>
		<string>-background</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>ProcessType</key>
	<string>Background</string>
	<key>LimitLoadToSessionType</key>
	<string>Aqua</string>
</dict>
</plist>
`
}

var plistVersionRe = regexp.MustCompile(`(<key>CFBundle(?:Short)?Version(?:String)?</key>\s*<string>)([^<]*)(</string>)`)

// plistVersion reads CFBundleShortVersionString from an Info.plist.
func plistVersion(plist string) string {
	for _, m := range plistVersionRe.FindAllStringSubmatch(plist, -1) {
		if strings.Contains(m[0], "ShortVersionString") {
			return m[2]
		}
	}
	return ""
}

// withPlistVersion sets both version keys of an Info.plist (after an update replaced the program).
func withPlistVersion(plist, v string) string {
	return plistVersionRe.ReplaceAllString(plist, "${1}"+xmlEscape(v)+"${3}")
}

// stripPSN drops the -psn_… argument older macOS versions pass to apps opened from the Finder.
func stripPSN(args []string) []string {
	out := make([]string, 0, len(args))
	for _, a := range args {
		if !strings.HasPrefix(a, "-psn_") {
			out = append(out, a)
		}
	}
	return out
}

// Battle.net on a Mac lists install folders in /Users/Shared/Battle.net/Agent/product.db.
var macInstallPathRe = regexp.MustCompile(`/(?:Applications|Users|Volumes)/[^\x00-\x1f"<>|*?]{0,200}?World of Warcraft`)
