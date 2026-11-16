package main

import (
	"embed"
	"flag"
	"log"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

//go:embed all:frontend/dist
var assets embed.FS

func main() {
	// Only an explicit --hidden (used by the login item) starts in the tray.
	// A normal double-click always shows the window.
	hidden := flag.Bool("hidden", false, "start hidden in the system tray")
	flag.Parse()

	cfg := loadConfig()
	// First launch: write the defaults down so the marketplace and folders are
	// real, editable settings instead of in-memory fallbacks.
	if err := cfg.saveDefaults(); err != nil {
		log.Printf("config: %v", err)
	}
	appService := NewAppService(cfg)
	scheduler := NewScheduler(appService)
	appService.SetScheduler(scheduler)

	// Say which first screen the window will show, so a headless smoke test and
	// a support log agree with what the user sees.
	if st := appService.State(); st.FirstRun {
		log.Printf("first run: no device in %s — showing the sign-in screen", cfg.DBPath)
	} else if st.Notice != "" {
		log.Printf("setup notice: %s", st.Notice)
	}

	app := application.New(application.Options{
		Name:        "Audiliberate",
		Description: "Audible library → tagged, chaptered M4B",
		Services: []application.Service{
			application.NewService(&SystemService{}),
			application.NewService(appService),
		},
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(assets),
		},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: true,
		},
	})

	window := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:            "Audiliberate",
		Width:            1100,
		Height:           720,
		MinWidth:         820,
		MinHeight:        560,
		BackgroundColour: application.NewRGB(12, 14, 20),
		URL:              "/",
		Hidden:           *hidden,
		Mac: application.MacWindow{
			TitleBar: application.MacTitleBarHiddenInset,
			Backdrop: application.MacBackdropNormal,
		},
	})

	// Close-to-tray: hide instead of quitting. The hook reads the live setting,
	// so toggling it in Settings applies to the next close without a restart,
	// and Quit from the tray/menu still exits for real.
	window.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
		if !appService.closeToTray() {
			return
		}
		window.Hide()
		event.Cancel()
	})

	trayUI := newTray(app, window, appService, scheduler)
	trayUI.watchTrayEvents()

	app.OnShutdown(func() {
		scheduler.Stop()
		_ = appService.Stop()
	})

	// Re-register a moved binary at login: the stored preference says the user
	// wants autostart, so make sure the OS entry still points here.
	if cfg.Autostart {
		go func() {
			if _, err := appService.SetAutostart(true); err != nil {
				log.Printf("autostart: %v", err)
			}
		}()
	}

	scheduler.Start()

	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
