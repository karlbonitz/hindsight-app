//go:build windows

package main

import (
	"context"
	"fmt"
	"os/exec"
	"time"

	"fyne.io/systray"
	"golang.org/x/sys/windows"
)

const hasTray = true

// singleInstance stops a second copy from running (two copies would upload twice and fight over files).
func singleInstance() (func(), bool) {
	name, _ := windows.UTF16PtrFromString(`Local\HindsightUploader`)
	h, err := windows.CreateMutex(nil, false, name)
	if err == windows.ERROR_ALREADY_EXISTS {
		if h != 0 {
			windows.CloseHandle(h)
		}
		return func() {}, false
	}
	return func() {
		if h != 0 {
			windows.CloseHandle(h)
		}
	}, true
}

func openWithShell(target string) {
	_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", target).Start()
}

func ago(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	}
	return t.Format("Jan 2")
}

func runTray(ctx context.Context, app *App) {
	onReady := func() {
		systray.SetIcon(trayIcon())
		systray.SetTitle("Hindsight")
		systray.SetTooltip("Hindsight")
		systray.SetOnTapped(func() { go app.ShowWindow("") }) // a click on the icon opens the window

		open := systray.AddMenuItem("Open Hindsight", "Status, sync, settings and what Hindsight does")
		systray.AddSeparator()
		lineUpload := systray.AddMenuItem("", "")
		lineUpload.Disable()
		lineErr := systray.AddMenuItem("", "")
		lineErr.Disable()
		lineErr.Hide()
		syncNow := systray.AddMenuItem("Sync now", "Upload new records and check for crowd data")
		systray.AddSeparator()
		quit := systray.AddMenuItem("Quit Hindsight", "Stop uploading until Hindsight starts again")

		refresh := func() {
			if app.setup.Load() {
				open.SetTitle("Install Hindsight...")
				lineUpload.SetTitle("Not installed yet")
				syncNow.Disable()
				systray.SetTooltip("Hindsight: not installed yet")
				return
			}
			open.SetTitle("Open Hindsight")
			syncNow.Enable()
			st := app.syncer.Status()
			upload := "Last upload: " + ago(st.LastUpload)
			if !st.LastUpload.IsZero() {
				upload += fmt.Sprintf(" (%d records)", st.LastUploaded)
			}
			lineUpload.SetTitle(upload)
			tip := "Hindsight: " + upload
			switch {
			case st.Busy:
				tip = "Hindsight: syncing..."
			case app.Snapshot().Paused:
				tip = "Hindsight: paused"
			}
			if st.Err != "" {
				msg := friendlyError(st.Err)
				if len(msg) > 90 {
					msg = msg[:90] + "..."
				}
				lineErr.SetTitle("Problem: " + msg)
				lineErr.Show()
				tip = "Hindsight: having trouble reaching the server"
			} else {
				lineErr.Hide()
			}
			systray.SetTooltip(tip)
		}
		refresh()

		go app.loop(ctx)
		go func() {
			ticker := time.NewTicker(2 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					systray.Quit()
					return
				case <-ticker.C:
					refresh()
				case <-open.ClickedCh:
					page := ""
					if app.setup.Load() {
						page = "install"
					}
					go app.ShowWindow(page)
				case <-syncNow.ClickedCh:
					app.request("sync")
				case <-quit.ClickedCh:
					app.log.Printf("quit from the tray")
					systray.Quit()
					return
				}
			}
		}()
	}
	systray.Run(onReady, func() {})
}
