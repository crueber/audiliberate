package main

import (
	"embed"
	"log"

	"github.com/wailsapp/wails/v3/pkg/application"
)

//go:embed all:frontend/dist
var assets embed.FS

//go:embed build/appicon.png
var appIcon []byte

func main() {
	cleanupStaleOldBinary()
	cfg := loadConfig()
	// First launch: write the defaults down so the marketplace and folders are
	// real, editable settings instead of in-memory fallbacks.
	if err := cfg.saveDefaults(); err != nil {
		log.Printf("config: %v", err)
	}
	appService := NewAppService(cfg)

	if st := appService.State(); st.FirstRun {
		log.Printf("first run: no device in %s — showing the sign-in screen", cfg.DBPath)
	} else if st.Notice != "" {
		log.Printf("setup notice: %s", st.Notice)
	}

	app := application.New(application.Options{
		Name:        "Audiliberate",
		Description: "Audible library → tagged, chaptered M4B",
		Icon:        appIcon,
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

	_ = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:            "Audiliberate",
		Width:            1120,
		Height:           760,
		MinWidth:         840,
		MinHeight:        580,
		BackgroundColour: application.NewRGB(12, 14, 20),
		URL:              "/",
		Mac: application.MacWindow{
			TitleBar: application.MacTitleBarDefault,
			Backdrop: application.MacBackdropNormal,
		},
		Linux: application.LinuxWindow{
			Icon: appIcon,
		},
	})

	appService.StartUpdateCheck()

	app.OnShutdown(func() {
		_ = appService.Stop()
	})

	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
