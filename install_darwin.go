//go:build darwin

package main

// Mac: Hindsight is Hindsight.app. Installing copies it into /Applications (or the user's own
// Applications folder when /Applications needs an administrator), and starting at login is a
// launch agent in ~/Library/LaunchAgents. The app has no Dock icon: its window is a page in the
// browser, and opening the app again shows it. A bare program started from Terminal (0.4 and
// older) keeps running as it always did, with no install step.

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

func platformSupports() supports {
	return supports{Install: bundleOf(runningExe()) != "", StartAtLogin: true}
}

func homeDir() string {
	home, _ := os.UserHomeDir()
	return home
}

func applicationsDirs() []string {
	return []string{"/Applications", filepath.Join(homeDir(), "Applications")}
}

func agentPath() string {
	return filepath.Join(homeDir(), "Library", "LaunchAgents", macAgentLabel+".plist")
}

func bundleExe(app string) string { return filepath.Join(app, "Contents", "MacOS", "Hindsight") }

func currentInstall() InstallInfo {
	info := InstallInfo{Running: runningExe(), DefaultDir: "/Applications"}
	for _, dir := range applicationsDirs() {
		app := filepath.Join(dir, macBundleName)
		if exe := bundleExe(app); exists(exe) {
			info.Installed, info.Dir, info.Exe = true, app, exe
			if plist, err := os.ReadFile(filepath.Join(app, "Contents", "Info.plist")); err == nil {
				info.Version = plistVersion(string(plist))
			}
			info.Here = samePath(exe, info.Running)
			return info
		}
	}
	return info
}

// copyTree copies a bundle, keeping each file's permissions. The copy carries no quarantine
// mark: macOS asks about an app downloaded from the internet once, not about this copy again.
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return os.MkdirAll(target, 0o755)
		case info.Mode()&fs.ModeSymlink != 0:
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, info.Mode().Perm())
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			out.Close()
			return err
		}
		return out.Close()
	})
}

// copyBundle puts a copy of src at dst, replacing an older one only once the copy is complete.
func copyBundle(src, dst string) error {
	tmp, old := dst+".new", dst+".old"
	_ = os.RemoveAll(tmp)
	if err := copyTree(src, tmp); err != nil {
		_ = os.RemoveAll(tmp)
		return err
	}
	_ = os.RemoveAll(old)
	if exists(dst) {
		if err := os.Rename(dst, old); err != nil {
			_ = os.RemoveAll(tmp)
			return err
		}
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Rename(old, dst)
		return err
	}
	_ = os.RemoveAll(old)
	return nil
}

// installSelf copies the running Hindsight.app into dir and sets up starting at login.
func installSelf(dir string, startAtLogin bool) (string, error) {
	src := bundleOf(runningExe())
	if src == "" {
		return "", errors.New("start Hindsight from Hindsight.app to install it")
	}
	if strings.TrimSpace(dir) == "" {
		dir = "/Applications"
	}
	dir = filepath.Clean(strings.TrimSpace(dir))
	if strings.EqualFold(filepath.Base(dir), macBundleName) {
		dir = filepath.Dir(dir)
	}
	if !filepath.IsAbs(dir) {
		return "", errors.New("pick a full folder path, like /Applications")
	}
	target := filepath.Join(dir, macBundleName)
	if !samePath(src, target) {
		err := copyBundle(src, target)
		if err != nil && dir == "/Applications" {
			// Some Macs need an administrator for /Applications: the user's own Applications folder doesn't.
			own := filepath.Join(homeDir(), "Applications")
			if mkErr := os.MkdirAll(own, 0o755); mkErr == nil {
				target = filepath.Join(own, macBundleName)
				err = copyBundle(src, target)
			}
		}
		if err != nil {
			return "", fmt.Errorf("copying Hindsight into %s: %w", dir, err)
		}
	}
	exe := bundleExe(target)
	if err := setAutostartFor(exe, startAtLogin); err != nil {
		return "", fmt.Errorf("start at login: %w", err)
	}
	return exe, nil
}

// prepareInstall runs at every start. Hindsight.app outside Applications, or opened for the first
// time after being dragged there, shows the install page (which also asks about starting at login).
func (a *App) prepareInstall() {
	running := runningExe()
	if bundleOf(running) == "" {
		return // a bare program started from Terminal: it runs as it always has
	}
	info := currentInstall()
	switch {
	case info.Here && a.state.AutostartSet:
		refreshRegistration(info.Exe)
		fixAutostart(info.Exe)
	case info.Installed && !info.Here:
		// Installed, but this is another copy (main hands over to the installed one before this).
	default:
		a.setup.Store(true)
	}
}

// refreshRegistration keeps the bundle's version (shown by the Finder) current after an update,
// which replaces only the program inside it.
func refreshRegistration(exe string) {
	app := bundleOf(exe)
	if app == "" {
		return
	}
	path := filepath.Join(app, "Contents", "Info.plist")
	plist, err := os.ReadFile(path)
	if err != nil {
		return
	}
	if updated := withPlistVersion(string(plist), version); updated != string(plist) && version != "dev" {
		_ = writeFileAtomic(path, []byte(updated))
	}
}

// ---------------------------------------------------------------------------
// Start at login

func autostartEnabled() bool { return exists(agentPath()) }

func setAutostart(on bool) error { return setAutostartFor(runningExe(), on) }

// setAutostartFor writes or removes the launch agent. It takes effect from the next login: loading
// it now would start a second copy. (Switching it off doesn't stop the running copy either.)
func setAutostartFor(exe string, on bool) error {
	path := agentPath()
	if !on {
		err := os.Remove(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return writeFileAtomic(path, []byte(launchAgentPlist(exe)))
}

// fixAutostart points an existing launch agent at exe (the app may have moved).
func fixAutostart(exe string) {
	if current, err := os.ReadFile(agentPath()); err == nil && string(current) != launchAgentPlist(exe) {
		_ = setAutostartFor(exe, true)
	}
}

// ---------------------------------------------------------------------------
// Uninstalling

func platformRegistrations() []removal {
	if path := agentPath(); exists(path) {
		return []removal{{Path: path, What: "Starting Hindsight when you log in (its launch agent)",
			run: func() error { return os.Remove(path) }}}
	}
	return nil
}

// platformProgram: the app (or the bare program), removed as Hindsight exits.
func platformProgram() []removal {
	running := runningExe()
	var plan []removal
	if app := bundleOf(running); app != "" {
		plan = append(plan, removal{Path: app, What: "The Hindsight app", later: true})
	} else {
		plan = append(plan, removal{Path: running, What: "The Hindsight program", later: true})
	}
	if info := currentInstall(); info.Installed && !samePath(info.Exe, running) {
		plan = append(plan, removal{Path: info.Dir, What: "The installed Hindsight app", later: true})
	}
	return plan
}

// removeLater: on a Mac a running program can remove itself. Only Hindsight.app bundles and
// regular files are removed, never any other folder.
func removeLater(paths []string) {
	for _, p := range paths {
		info, err := os.Lstat(p)
		switch {
		case err != nil:
		case info.IsDir() && filepath.Base(p) == macBundleName:
			_ = os.RemoveAll(p)
		case info.Mode().IsRegular():
			_ = os.Remove(p)
		}
	}
}

// ---------------------------------------------------------------------------
// What the privacy page lists for a Mac

func platformReads() []pathNote {
	return []pathNote{{"/Users/Shared/Battle.net/Agent/product.db", "Only the folder paths in it, to find WoW."}}
}

func platformWrites() []pathNote {
	info := currentInstall()
	where := info.Dir
	if where == "" {
		if where = bundleOf(info.Running); where == "" {
			where = info.Running
		}
	}
	return []pathNote{
		{where, "The app."},
		{agentPath(), "Its launch agent, only while \"Start when you log in\" is on."},
	}
}

func browseRoots() []string {
	return []string{"/Applications", homeDir(), "/Volumes"}
}
