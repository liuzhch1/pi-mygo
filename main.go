package main

import (
	"context"
	"log"
	"path/filepath"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/liuzhch1/pi-mygo/internal/app"
)

func main() {
	a := app.New()
	mygo.App.WhenReady(func() {
		dir, err := mygo.App.Path(mygo.PathUserData)
		if err == nil {
			a.StorePath = filepath.Join(dir, "state.json")
		}
		a.Window = mygo.NewWindow(mygo.WindowOptions{
			Title: "Pi", Width: 1180, Height: 820, MinWidth: 900, MinHeight: 600,
			StateKey: "main", TitleBarStyle: mygo.TitleBarHidden, TitleBarHeight: 48,
			TrafficLightPosition: &mygo.Point{X: 20, Y: 17},
			Content:              ui.View(a.View),
		})
		a.Window.OnClose(func(event *mygo.CloseEvent) {
			a.Close()
		})
		a.Window.OnClosed(a.Close)
		a.Window.OnFocus(func() {
			a.LoadModels(true)
			a.RefreshGitBranch()
		})
		a.StartMaintenance(context.Background())
		a.Boot()
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
