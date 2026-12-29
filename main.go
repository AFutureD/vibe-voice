package main

import (
	"log"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type app struct {
	status *ui.Signal[string]
}

func newApp() *app {
	return &app{
		status: ui.NewSignal("Ready to connect Xiaomi Bluetooth Remote"),
	}
}

var (
	pageStyle  = s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(12), s.Padding(24))
	titleStyle = s.Of(s.FontSize(24), s.FontWeight(s.Bold))
	mutedStyle = s.TextColor(s.Palette.TextMuted)
)

func (a *app) view() {
	ui.Column().Style(pageStyle).Children(func() {
		ui.Text("Xiaomi Remote").Style(titleStyle)
		ui.Text(a.status).Style(mutedStyle)
	})
}

func main() {
	a := newApp()
	mygo.App.WhenReady(func() {
		mygo.NewWindow(mygo.WindowOptions{
			Title:     "Xiaomi Remote",
			Width:     960,
			Height:    680,
			MinWidth:  640,
			MinHeight: 480,
			StateKey:  "main",
			Content:   ui.View(a.view),
		})
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
