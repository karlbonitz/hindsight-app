//go:build !windows

package main

import "context"

// No tray outside Windows (yet): the uploader runs in the terminal.
const hasTray = false

func runTray(ctx context.Context, app *App) { app.loop(ctx) }
