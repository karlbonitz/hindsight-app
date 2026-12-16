//go:build windows

package main

// The app window on Windows: the page shown by Edge's engine (part of Windows 10 and 11) as an app
// window of its own, with no address bar or tabs, and its own browser data folder (removed on
// uninstall). Without Edge, the page opens in the default browser.

import (
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	user32                       = windows.NewLazySystemDLL("user32.dll")
	procEnumWindows              = user32.NewProc("EnumWindows")
	procGetWindowTextW           = user32.NewProc("GetWindowTextW")
	procGetClassNameW            = user32.NewProc("GetClassNameW")
	procIsWindowVisible          = user32.NewProc("IsWindowVisible")
	procIsIconic                 = user32.NewProc("IsIconic")
	procShowWindow               = user32.NewProc("ShowWindow")
	procSetForegroundWindow      = user32.NewProc("SetForegroundWindow")
	procPostMessageW             = user32.NewProc("PostMessageW")
	procAllowSetForegroundWindow = user32.NewProc("AllowSetForegroundWindow")
)

const (
	windowTitle = "Hindsight" // the page's <title>; Edge app windows show only that
	swRestore   = 9
	wmClose     = 0x0010
	asfwAny     = 0xFFFFFFFF
)

type Window struct {
	log *log.Logger
}

func newWindow(logger *log.Logger) *Window { return &Window{log: logger} }

// allowForeground lets the running Hindsight bring its window forward when a second start (which
// has the user's click) asks it to.
func allowForeground() { procAllowSetForegroundWindow.Call(asfwAny) }

// appWindows finds open Hindsight app windows: Chromium windows titled exactly "Hindsight".
// (A Hindsight page in a normal browser window has the browser's name in its title.)
// One callback for the whole run: Windows allows only so many.
var (
	enumMu    sync.Mutex
	enumFound []uintptr
	enumCB    = syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
		if visible, _, _ := procIsWindowVisible.Call(hwnd); visible == 0 {
			return 1
		}
		buf := make([]uint16, 256)
		n, _, _ := procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if windows.UTF16ToString(buf[:n]) != "Chrome_WidgetWin_1" {
			return 1
		}
		n, _, _ = procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if windows.UTF16ToString(buf[:n]) == windowTitle {
			enumFound = append(enumFound, hwnd)
		}
		return 1
	})
)

func appWindows() []uintptr {
	enumMu.Lock()
	defer enumMu.Unlock()
	enumFound = nil
	procEnumWindows.Call(enumCB, 0)
	return append([]uintptr(nil), enumFound...)
}

func findEdge() string {
	const appPath = `SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths\msedge.exe`
	for _, root := range []registry.Key{registry.CURRENT_USER, registry.LOCAL_MACHINE} {
		if k, err := registry.OpenKey(root, appPath, registry.QUERY_VALUE); err == nil {
			v, _, err := k.GetStringValue("")
			k.Close()
			if err == nil && exists(v) {
				return v
			}
		}
	}
	for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles", "LOCALAPPDATA"} {
		if base := os.Getenv(env); base != "" {
			if p := filepath.Join(base, "Microsoft", "Edge", "Application", "msedge.exe"); exists(p) {
				return p
			}
		}
	}
	return ""
}

// Open brings an open Hindsight window forward, or opens one on url.
func (w *Window) Open(url string) {
	if wins := appWindows(); len(wins) > 0 {
		hwnd := wins[0]
		if iconic, _, _ := procIsIconic.Call(hwnd); iconic != 0 {
			procShowWindow.Call(hwnd, swRestore)
		}
		procSetForegroundWindow.Call(hwnd)
		return
	}
	edge := findEdge()
	if edge == "" {
		openWithShell(url)
		return
	}
	cmd := exec.Command(edge,
		"--app="+url,
		"--user-data-dir="+filepath.Join(windowDataDir(), "Window"),
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-background-mode",
		"--window-size=1100,820",
	)
	if err := cmd.Start(); err != nil {
		w.log.Printf("opening the window with Edge: %v (opening it in the browser instead)", err)
		openWithShell(url)
		return
	}
	go func() { _ = cmd.Wait() }()
}

// Close closes open Hindsight windows (before uninstalling removes their data).
func (w *Window) Close() {
	for _, hwnd := range appWindows() {
		procPostMessageW.Call(hwnd, wmClose, 0, 0)
	}
}
