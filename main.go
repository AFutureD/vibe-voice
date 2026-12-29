package main

import (
	"fmt"
	"log"
	"runtime"
	"runtime/debug"
	"strings"
	"sync/atomic"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"xiaomi-remote/internal/bridge"
	"xiaomi-remote/internal/store"
	"xiaomi-remote/internal/uiapp"
	"xiaomi-remote/modules/ble"
	"xiaomi-remote/modules/macos"
)

func buildRuntime() (*bridge.Controller, *uiapp.App) {
	var initWarnings []string

	bleMgr, err := ble.NewManager()
	if err != nil {
		initWarnings = append(initWarnings, fmt.Sprintf("Bluetooth module unavailable: %v", err))
	}

	host, err := macos.NewHost()
	if err != nil {
		initWarnings = append(initWarnings, fmt.Sprintf("macOS host module unavailable: %v", err))
	}

	st, err := store.Open("")
	if err != nil {
		initWarnings = append(initWarnings, fmt.Sprintf("Persistent store unavailable: %v", err))
	}

	ctrl := bridge.NewController(bleMgr, host, st)
	app := uiapp.New(ctrl, strings.Join(initWarnings, " | "))
	return ctrl, app
}

func main() {
	// Keep Go heap compact for a long-lived menu bar utility app without sacrificing latency.
	debug.SetGCPercent(50)

	ctrl, app := buildRuntime()
	defer ctrl.Close()

	mygo.App.SetName("Xiaomi Remote")

	var (
		quitting atomic.Bool
		mainWin  *mygo.Window
		trayMgr  *trayManager
	)

	showMainWindow := func() {
		mygo.RunOnMain(func() {
			if mainWin == nil {
				return
			}
			if runtime.GOOS == "darwin" {
				mygo.App.Dock.Show()
			}
			mygo.App.Show()
			if mainWin.IsMinimized() {
				mainWin.Restore()
			}
			mainWin.Show()
			mainWin.Focus()
			mygo.App.Focus()
		})
	}

	requestQuit := func() {
		quitting.Store(true)
		if trayMgr != nil {
			trayMgr.Stop()
		}
		ctrl.Close()
		mygo.App.Quit()
	}

	// Keep the app alive in the macOS menu bar when windows are hidden/closed.
	mygo.App.OnWindowAllClosed(func() {})

	// Handle Cmd+Q and macOS logout/shutdown cleanly: allow window close and restore UserKeyMapping.
	mygo.App.OnBeforeQuit(func(*mygo.QuitEvent) {
		quitting.Store(true)
		if trayMgr != nil {
			trayMgr.Stop()
		}
		ctrl.Close()
	})

	mygo.App.OnQuitCanceled(func() {
		quitting.Store(false)
	})

	mygo.App.OnWillQuit(func(*mygo.QuitEvent) {
		if trayMgr != nil {
			trayMgr.Destroy()
		}
		ctrl.Close()
	})

	mygo.App.OnActivate(func(hasVisibleWindows bool) {
		if mainWin == nil {
			return
		}
		if !hasVisibleWindows || !mainWin.IsVisible() {
			showMainWindow()
		} else {
			mainWin.Focus()
		}
	})

	mygo.App.WhenReady(func() {
		ctrl.Start()

		mainWin = mygo.NewWindow(mygo.WindowOptions{
			Title:     "Xiaomi Remote",
			Width:     1060,
			Height:    760,
			MinWidth:  900,
			MinHeight: 620,
			StateKey:  "main",
			Content:   ui.View(app.View),
		})

		mainWin.OnClose(func(e *mygo.CloseEvent) {
			if quitting.Load() || e.Quitting {
				return
			}
			// Hide to the macOS menu bar without stopping BLE voice bridge, CoreAudio, or HID mapping.
			e.PreventDefault()
			mainWin.Hide()
			if runtime.GOOS == "darwin" {
				mygo.App.Dock.Hide()
			}
			go func() {
				runtime.GC()
				debug.FreeOSMemory()
			}()
		})

		var err error
		trayMgr, err = newTrayManager(ctrl, showMainWindow, requestQuit)
		if err != nil {
			log.Printf("menu bar tray unavailable: %v", err)
		}
	})

	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
