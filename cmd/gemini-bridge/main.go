package main

//go:generate go run ../../scripts/genicon -out ../.. -arch amd64

import (
	"flag"
	"log"
	"os"

	"gemini-bridge/internal/bridge"
	"gemini-bridge/internal/desktop"
)

func main() {
	configPath := flag.String("config", bridge.DefaultConfigPath(), "Path to persistent config JSON")
	startHidden := flag.Bool("hidden", false, "Start minimized in the system tray")
	installDir := flag.String("install-dir", "", "Override gb.exe install directory (default ~/.gemini/users/user1)")
	flag.Parse()

	svc, openErr := bridge.Open(bridge.Options{
		ConfigPath:  *configPath,
		StartHidden: *startHidden,
		InstallDir:  *installDir,
	})
	openFault := ""
	if openErr == nil {
		if serr := svc.Start(); serr != nil {
			svc.SetFault(serr.Error())
		}
	} else {
		openFault = openErr.Error()
		log.Printf("gemini-bridge: %v", openErr)
	}
	app := desktop.NewWithFault(svc, openFault)
	if err := app.Run(); err != nil {
		log.Printf("gemini-bridge: %v", err)
		os.Exit(1)
	}
}
