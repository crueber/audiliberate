package main

import (
	_ "embed"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// trayIcon is a small PNG derived from the app icon; tray hosts expect a
// compact bitmap rather than the 1024px application icon.
//
//go:embed assets/tray.png
var trayIcon []byte

// tray owns the system tray item and keeps its menu labels in step with the
// run state. The menu is the only UI when the app starts with --hidden.
type tray struct {
	app    *application.App
	window *application.WebviewWindow
	svc    *AppService
	sched  *Scheduler

	item       *application.SystemTray
	menu       *application.Menu
	statusItem *application.MenuItem
	runItem    *application.MenuItem
	stopItem   *application.MenuItem

	lastStatus  string
	lastTooltip string
}

// newTray builds and installs the tray item. It must be called after the
// application and window exist but before app.Run.
func newTray(app *application.App, window *application.WebviewWindow, svc *AppService, sched *Scheduler) *tray {
	t := &tray{app: app, window: window, svc: svc, sched: sched}

	t.item = app.SystemTray.New()
	t.item.SetIcon(trayIcon)
	t.item.SetTooltip("Audiliberate")

	t.menu = app.NewMenu()
	t.statusItem = t.menu.Add("Idle")
	t.statusItem.SetEnabled(false)
	t.menu.AddSeparator()
	t.menu.Add("Show Window").OnClick(func(*application.Context) { t.showWindow() })
	t.runItem = t.menu.Add("Run now").OnClick(func(*application.Context) { t.runNow() })
	t.stopItem = t.menu.Add("Stop").OnClick(func(*application.Context) { t.stop() })
	t.menu.Add("Open Library").OnClick(func(*application.Context) { t.openLibrary() })
	t.menu.AddSeparator()
	t.menu.Add("Quit Audiliberate").OnClick(func(*application.Context) {
		if app := application.Get(); app != nil {
			app.Quit()
		}
	})

	t.item.SetMenu(t.menu)
	// A plain click brings the window back; the menu stays on right click.
	t.item.OnClick(func() { t.showWindow() })

	t.refresh()
	return t
}

// showWindow restores the window from the tray.
func (t *tray) showWindow() {
	if t.window == nil {
		return
	}
	t.window.Show()
	t.window.Focus()
}

// runNow kicks off an incremental sync plus an all-books run.
func (t *tray) runNow() {
	if err := t.svc.RunScheduled(); err != nil {
		t.svc.logf("tray: run not started: %v", err)
	}
	t.refresh()
}

// stop cancels the run in progress.
func (t *tray) stop() {
	if err := t.svc.Stop(); err != nil {
		t.svc.logf("tray: stop failed: %v", err)
	}
	t.refresh()
}

// openLibrary reveals the configured library folder.
func (t *tray) openLibrary() {
	dir := t.svc.configSnapshot().LibraryDir
	if dir == "" {
		return
	}
	if err := openPath(dir); err != nil {
		t.svc.logf("tray: open library: %v", err)
	}
}

// refresh updates the label-only parts of the menu, skipping no-op writes so
// the tray host is not spammed with D-Bus property notifications.
func (t *tray) refresh() {
	status := t.statusLabel()
	if status != t.lastStatus {
		t.statusItem.SetLabel(status)
		t.lastStatus = status
	}

	running := t.svc.IsRunning()
	t.runItem.SetEnabled(!running)
	t.stopItem.SetEnabled(running)

	tooltip := "Audiliberate — " + status
	if tooltip != t.lastTooltip {
		t.item.SetTooltip(tooltip)
		t.lastTooltip = tooltip
	}
}

// statusLabel is the first, non-clickable row: what the app is doing and when
// it will next do something on its own.
func (t *tray) statusLabel() string {
	if t.svc.IsRunning() {
		return "Running…"
	}
	st := t.svc.ScheduleStatus()
	if !st.Enabled {
		return "Idle — schedule off"
	}
	if st.NextRun == "" {
		return "Idle — no next run"
	}
	if st.NextIn != "" {
		return "Idle — next run " + st.NextIn
	}
	return "Idle"
}

// watchTrayEvents keeps the tray labels fresh as runs and schedules change.
// Listeners fire on whichever goroutine emitted, so hop to the main thread.
func (t *tray) watchTrayEvents() {
	for _, name := range []string{"run:done", "schedule:next", "schedule:fired"} {
		t.app.Event.On(name, func(*application.CustomEvent) {
			application.InvokeAsync(t.refresh)
		})
	}
}
