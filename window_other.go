//go:build !windows

package main

import (
	"log"
	"os/exec"
	"runtime"
)

// The app window on Mac and Linux, for now: the page in the default browser.
type Window struct{ log *log.Logger }

func newWindow(logger *log.Logger) *Window { return &Window{log: logger} }

func (w *Window) Open(url string) { openWithShell(url) }

func (w *Window) Close() {}

func allowForeground() {}

func openWithShell(target string) {
	opener := "xdg-open"
	if runtime.GOOS == "darwin" {
		opener = "open"
	}
	_ = exec.Command(opener, target).Start()
}
