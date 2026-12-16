//go:build windows

package main

// Windows: Hindsight installs for the current user only (no administrator prompt), into
// %LOCALAPPDATA%\Programs\Hindsight. It is listed in Settings → Apps (the HKCU Uninstall key),
// has a Start menu shortcut, and can start when you sign in (the HKCU Run key).

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	uninstallKey = `Software\Microsoft\Windows\CurrentVersion\Uninstall\Hindsight`
	runKey       = `Software\Microsoft\Windows\CurrentVersion\Run`
	runValue     = "HindsightUploader" // the name 0.4.0 used: an old entry is replaced, not doubled
	exeName      = "Hindsight.exe"
)

func platformSupports() supports { return supports{Install: true, StartAtLogin: true, Tray: true} }

func defaultInstallDir() string {
	return filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "Hindsight")
}

func startMenuShortcut() string {
	return filepath.Join(os.Getenv("APPDATA"), "Microsoft", "Windows", "Start Menu", "Programs", "Hindsight.lnk")
}

// windowDataDir holds the app window's browser data (Edge's engine). Removed on uninstall.
func windowDataDir() string { return filepath.Join(os.Getenv("LOCALAPPDATA"), "Hindsight") }

func runningExe() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return exe
}

func samePath(a, b string) bool {
	return a != "" && b != "" && strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

func currentInstall() InstallInfo {
	info := InstallInfo{Running: runningExe(), DefaultDir: defaultInstallDir()}
	k, err := registry.OpenKey(registry.CURRENT_USER, uninstallKey, registry.QUERY_VALUE)
	if err != nil {
		return info
	}
	defer k.Close()
	exe, _, _ := k.GetStringValue("AppPath")
	dir, _, _ := k.GetStringValue("InstallLocation")
	ver, _, _ := k.GetStringValue("DisplayVersion")
	if exe != "" && exists(exe) {
		info.Installed, info.Exe, info.Dir, info.Version = true, exe, dir, ver
		info.Here = samePath(exe, info.Running)
	}
	return info
}

// installSelf copies this program into dir (its own Hindsight folder) and registers it.
func installSelf(dir string, startAtLogin bool) (string, error) {
	if strings.TrimSpace(dir) == "" {
		dir = defaultInstallDir()
	}
	dir = filepath.Clean(strings.Trim(strings.TrimSpace(dir), `"`))
	if !filepath.IsAbs(dir) {
		return "", errors.New("pick a full folder path, like C:\\Games")
	}
	// Always a folder of its own: uninstalling then never touches anything else.
	if !strings.EqualFold(filepath.Base(dir), "Hindsight") {
		dir = filepath.Join(dir, "Hindsight")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("creating %s: %w", dir, err)
	}
	target := filepath.Join(dir, exeName)
	if self := runningExe(); !samePath(self, target) {
		if err := copyFile(self, target); err != nil {
			return "", fmt.Errorf("copying Hindsight into %s: %w", dir, err)
		}
	}
	if err := register(target); err != nil {
		return "", err
	}
	if err := setAutostartFor(target, startAtLogin); err != nil {
		return "", fmt.Errorf("start when you sign in: %w", err)
	}
	return target, nil
}

// register adds (or refreshes) the Settings → Apps entry and the Start menu shortcut for exe.
func register(exe string) error {
	dir := filepath.Dir(exe)
	k, _, err := registry.CreateKey(registry.CURRENT_USER, uninstallKey, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("adding Hindsight to Settings → Apps: %w", err)
	}
	defer k.Close()
	size := uint32(0)
	if info, err := os.Stat(exe); err == nil {
		size = uint32(info.Size() / 1024)
	}
	for name, value := range map[string]string{
		"DisplayName":     "Hindsight",
		"DisplayVersion":  version,
		"Publisher":       "Hindsight",
		"DisplayIcon":     exe + ",0",
		"InstallLocation": dir,
		"UninstallString": `"` + exe + `" -uninstall`,
		"URLInfoAbout":    statusPageURL,
		"HelpLink":        statusPageURL,
		"Comments":        "Shares the Hindsight addon's anonymous quest records and keeps its crowd data up to date.",
		"InstallDate":     time.Now().Format("20060102"),
		"AppPath":         exe,
	} {
		if err := k.SetStringValue(name, value); err != nil {
			return fmt.Errorf("adding Hindsight to Settings → Apps: %w", err)
		}
	}
	for name, value := range map[string]uint32{"NoModify": 1, "NoRepair": 1, "EstimatedSize": size} {
		if err := k.SetDWordValue(name, value); err != nil {
			return fmt.Errorf("adding Hindsight to Settings → Apps: %w", err)
		}
	}
	if err := createShortcut(startMenuShortcut(), exe, "", dir, "Hindsight for WoW Forever"); err != nil {
		return fmt.Errorf("adding the Start menu shortcut: %w", err)
	}
	return nil
}

// refreshRegistration keeps the Settings → Apps entry's version and size current after an update.
func refreshRegistration(exe string) {
	k, err := registry.OpenKey(registry.CURRENT_USER, uninstallKey, registry.SET_VALUE)
	if err != nil {
		return
	}
	defer k.Close()
	_ = k.SetStringValue("DisplayVersion", version)
	if info, err := os.Stat(exe); err == nil {
		_ = k.SetDWordValue("EstimatedSize", uint32(info.Size()/1024))
	}
}

// prepareInstall runs at every start. The installed copy refreshes its Settings → Apps entry (its
// version changes with updates). A copy that ran before installing existed (0.4.0 and older, from
// a folder of the player's choosing) registers where it is. A fresh download shows the install page.
func (a *App) prepareInstall() {
	info := currentInstall()
	switch {
	case info.Here:
		refreshRegistration(info.Exe)
		fixAutostart(info.Exe)
	case a.state.used():
		if err := register(info.Running); err != nil {
			a.log.Printf("adding Hindsight to Settings → Apps: %v", err)
			return
		}
		fixAutostart(info.Running)
		a.log.Printf("Hindsight is now listed in Settings → Apps, with a Start menu shortcut (program in %s)", filepath.Dir(info.Running))
	default:
		a.setup.Store(true)
	}
}

// fixAutostart: an entry from before -background existed would open the window at every sign-in,
// and one for another copy would start that one. Point it at exe, in the background.
func fixAutostart(exe string) {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return
	}
	v, _, err := k.GetStringValue(runValue)
	k.Close()
	if err != nil || v == "" {
		return
	}
	if want := `"` + exe + `" -background`; !strings.EqualFold(v, want) {
		_ = setAutostartFor(exe, true)
	}
}

// ---------------------------------------------------------------------------
// Start when you sign in

func autostartEnabled() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	v, _, err := k.GetStringValue(runValue)
	return err == nil && v != ""
}

func setAutostart(on bool) error { return setAutostartFor(runningExe(), on) }

// setAutostartFor starts exe in the background (tray only) when you sign in.
func setAutostartFor(exe string, on bool) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if !on {
		err := k.DeleteValue(runValue)
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return err
	}
	return k.SetStringValue(runValue, `"`+exe+`" -background`)
}

// ---------------------------------------------------------------------------
// Uninstalling

// platformRegistrations: what would start or list Hindsight, removed first.
func platformRegistrations() []removal {
	var plan []removal
	if autostartEnabled() {
		plan = append(plan, removal{Path: `HKEY_CURRENT_USER\` + runKey + `\` + runValue, What: "Starting Hindsight when you sign in to Windows",
			run: func() error { return setAutostartFor("", false) }})
	}
	if k, err := registry.OpenKey(registry.CURRENT_USER, uninstallKey, registry.QUERY_VALUE); err == nil {
		k.Close()
		plan = append(plan, removal{Path: `HKEY_CURRENT_USER\` + uninstallKey, What: "Its entry in Settings → Apps",
			run: func() error { return registry.DeleteKey(registry.CURRENT_USER, uninstallKey) }})
	}
	if link := startMenuShortcut(); exists(link) {
		plan = append(plan, removal{Path: link, What: "The Start menu shortcut", run: func() error { return os.Remove(link) }})
	}
	return plan
}

// platformProgram: the program and the window's browser data, removed once Hindsight has exited.
func platformProgram() []removal {
	var plan []removal
	if dir := windowDataDir(); exists(dir) {
		plan = append(plan, removal{Path: dir, What: "The app window's browser data", later: true})
	}
	exe := runningExe()
	plan = append(plan, removal{Path: exe, What: "The Hindsight program", later: true})
	if info := currentInstall(); info.Installed && !samePath(info.Exe, exe) {
		plan = append(plan, removal{Path: info.Exe, What: "The installed Hindsight program", later: true})
	}
	return plan
}

// removeLater deletes the program and the window's data after this process exits: a running
// program can't delete itself on Windows. A hidden cmd waits for it, then removes the files; the
// program's folder only goes if nothing else is left in it.
func removeLater(paths []string) {
	var steps []string
	var waitFor []string
	for _, p := range paths {
		if p == "" || strings.ContainsAny(p, `"%`) {
			continue // can't be quoted safely for cmd; left for the player to delete
		}
		if strings.EqualFold(filepath.Ext(p), ".exe") {
			steps = append(steps, fmt.Sprintf(`del /f /q "%s" "%s.old" "%s.new" 2>nul`, p, p, p))
			steps = append(steps, fmt.Sprintf(`rmdir "%s" 2>nul`, filepath.Dir(p)))
		} else if strings.EqualFold(filepath.Base(p), "Hindsight") {
			steps = append(steps, fmt.Sprintf(`rmdir /s /q "%s" 2>nul`, p))
		} else {
			continue
		}
		waitFor = append(waitFor, fmt.Sprintf(`if not exist "%s"`, p))
	}
	if len(steps) == 0 {
		return
	}
	// Up to about a minute: wait a second, try, stop once everything is gone.
	line := fmt.Sprintf(`for /L %%i in (1,1,60) do (ping -n 2 127.0.0.1 >nul & %s & %s exit)`,
		strings.Join(steps, " & "), strings.Join(waitFor, " "))
	cmd := exec.Command("cmd.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine:       `cmd.exe /d /s /c "` + line + `"`, // /s: only the outer quotes are removed
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW, // a hidden console that ping shares, never a window
	}
	cmd.Dir = os.TempDir() // not inside a folder being removed
	_ = cmd.Start()
}

// ---------------------------------------------------------------------------
// What the privacy page lists for Windows

func platformReads() []pathNote {
	return []pathNote{
		{`HKEY_LOCAL_MACHINE\SOFTWARE\WOW6432Node\Blizzard Entertainment\World of Warcraft`, "Only the install path, to find WoW."},
		{filepath.Join(os.Getenv("ProgramData"), "Battle.net", "Agent", "product.db"), "Only the folder paths in it, to find WoW."},
	}
}

func platformWrites() []pathNote {
	info := currentInstall()
	dir := info.Dir
	if dir == "" {
		dir = filepath.Dir(info.Running)
	}
	return []pathNote{
		{dir, "The program."},
		{startMenuShortcut(), "The Start menu shortcut."},
		{`HKEY_CURRENT_USER\` + uninstallKey, "Its entry in Settings → Apps."},
		{`HKEY_CURRENT_USER\` + runKey, `The "HindsightUploader" value, only while "Start when you sign in" is on.`},
		{windowDataDir(), "The app window's browser data (Edge's engine draws the window)."},
	}
}

func browseRoots() []string {
	var out []string
	for c := 'A'; c <= 'Z'; c++ {
		d := string(c) + `:\`
		if exists(d) {
			out = append(out, d)
		}
	}
	return out
}
