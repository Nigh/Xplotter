package main

import (
	"log"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

var mainWindow *mygo.Window

func main() {
	mygo.App.WhenReady(func() {
		mainWindow = mygo.NewWindow(mygo.WindowOptions{
			Title: "Xplotter — 绘图仪控制台",
			Width: 1420, Height: 900, MinWidth: 1120, MinHeight: 720,
			Content: ui.View(view),
		})
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
