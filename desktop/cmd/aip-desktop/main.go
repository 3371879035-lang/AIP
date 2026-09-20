package main

import (
	"embed"
	"fmt"
	"os"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
)

//go:embed all:frontend/dist
var assets embed.FS

var version = "dev"

func main() {
	app, err := NewApp()
	if err != nil {
		fmt.Fprintln(os.Stderr, "AIP:", err)
		os.Exit(1)
	}
	err = wails.Run(&options.App{
		Title:                    "AIP",
		Width:                    1380,
		Height:                   860,
		MinWidth:                 880,
		MinHeight:                620,
		BackgroundColour:         &options.RGBA{R: 247, G: 247, B: 244, A: 255},
		AssetServer:              &assetserver.Options{Assets: assets},
		OnStartup:                app.startup,
		Bind:                     []any{app},
		EnableDefaultContextMenu: false,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "AIP:", err)
		os.Exit(1)
	}
}
