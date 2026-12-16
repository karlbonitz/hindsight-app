package main

import (
	"slices"
	"strings"
	"testing"
)

func TestBundleOf(t *testing.T) {
	for exe, want := range map[string]string{
		"/Applications/Hindsight.app/Contents/MacOS/Hindsight":      "/Applications/Hindsight.app",
		"/Users/a/Downloads/Hindsight.app/Contents/MacOS/Hindsight": "/Users/a/Downloads/Hindsight.app",
		"/usr/local/bin/hindsight-uploader-macos-arm64":             "",
		"/Applications/Hindsight.app/Contents/Resources/Hindsight":  "",
	} {
		if got := bundleOf(exe); got != want {
			t.Errorf("bundleOf(%q) = %q, want %q", exe, got, want)
		}
	}
}

func TestLaunchAgentStartsInTheBackground(t *testing.T) {
	plist := launchAgentPlist("/Users/R&D <test>/Applications/Hindsight.app/Contents/MacOS/Hindsight")
	for _, want := range []string{
		"<string>" + macAgentLabel + "</string>",
		"<string>/Users/R&amp;D &lt;test&gt;/Applications/Hindsight.app/Contents/MacOS/Hindsight</string>",
		"<string>-background</string>",
		"<key>RunAtLoad</key>\n\t<true/>",
	} {
		if !strings.Contains(plist, want) {
			t.Errorf("launch agent lacks %q:\n%s", want, plist)
		}
	}
}

func TestPlistVersion(t *testing.T) {
	plist := "<dict>\n\t<key>CFBundleShortVersionString</key>\n\t<string>0.5.0</string>\n\t<key>CFBundleVersion</key>\n\t<string>0.5.0</string>\n</dict>"
	if v := plistVersion(plist); v != "0.5.0" {
		t.Errorf("version %q", v)
	}
	updated := withPlistVersion(plist, "0.6.0")
	if plistVersion(updated) != "0.6.0" || strings.Contains(updated, "0.5.0") {
		t.Errorf("updated: %s", updated)
	}
}

func TestFinderArgumentIsIgnored(t *testing.T) {
	if got := stripPSN([]string{"-psn_0_12345", "-background"}); !slices.Equal(got, []string{"-background"}) {
		t.Errorf("got %v", got)
	}
}

func TestMacProductDBPaths(t *testing.T) {
	data := []byte("\x12\x1f/Applications/World of Warcraft\x1a\x05other\x00/Volumes/Games/World of Warcraft\x00")
	got := macInstallPathRe.FindAllString(string(data), -1)
	if !slices.Equal(got, []string{"/Applications/World of Warcraft", "/Volumes/Games/World of Warcraft"}) {
		t.Errorf("got %q", got)
	}
}
