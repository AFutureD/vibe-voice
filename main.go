package main

import (
	"fmt"
	"log"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/egoist/mygo"
	_ "github.com/egoist/mygo/locales/zh-Hans"
	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/ui"

	"xiaomi-remote/internal/bridge"
	"xiaomi-remote/internal/store"
	"xiaomi-remote/internal/uiapp"
	"xiaomi-remote/modules/ble"
	"xiaomi-remote/modules/macos"
	"xiaomi-remote/modules/stage3d"
)

func localeForSetting(lang string) string {
	switch strings.TrimSpace(lang) {
	case "zh-Hans":
		return "zh-Hans"
	case "en":
		return "en"
	default:
		return ""
	}
}

func buildAppMenu() *mygo.Menu {
	return mygo.NewMenu([]*mygo.MenuItem{
		{
			Label: "Xiaomi Remote",
			Submenu: []*mygo.MenuItem{
				{Role: mygo.RoleAbout},
				updater.MenuItem(),
				mygo.Separator(),
				{Role: mygo.RoleHide},
				{Role: mygo.RoleHideOthers},
				{Role: mygo.RoleUnhide},
				mygo.Separator(),
				{Role: mygo.RoleQuit},
			},
		},
		{Role: mygo.RoleEditMenu},
		{Role: mygo.RoleWindowMenu},
	})
}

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
	app := uiapp.New(ctrl, strings.Join(initWarnings, " | ")).
		SetStage3DFactory(stage3d.NewStage)
	return ctrl, app
}

func main() {
	// Keep Go heap compact for a long-lived menu bar utility app without sacrificing latency.
	debug.SetGCPercent(50)

	ctrl, app := buildRuntime()
	defer func() {
		_ = app.Close()
		ctrl.Close()
	}()

	mygo.App.SetName("Xiaomi Remote")
	mygo.App.SetLanguages("en", "zh-Hans")
	mygo.Use(updater.New(updater.Options{
		OfferRelaunch: true,
		ErrorDetail: func(err error) string {
			log.Printf("updater: check failed: %v", err)
			return err.Error()
		},
	}))

	var langMu sync.Mutex
	lastLang := ctrl.Snapshot().Settings.Language
	mygo.App.SetLocale(localeForSetting(lastLang))

	unsubLang := ctrl.Subscribe(func(snap bridge.Snapshot) {
		next := snap.Settings.Language
		langMu.Lock()
		changed := next != lastLang
		if changed {
			lastLang = next
		}
		langMu.Unlock()
		if changed {
			mygo.App.SetLocale(localeForSetting(next))
		}
	})
	defer unsubLang()

	unsubAppMenu := mygo.App.OnLocaleChanged(func(string) {
		mygo.App.SetMenu(buildAppMenu())
	})
	defer unsubAppMenu()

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
		_ = app.Close()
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
		_ = app.Close()
		ctrl.Close()
	})

	mygo.App.OnQuitCanceled(func() {
		quitting.Store(false)
	})

	mygo.App.OnWillQuit(func(*mygo.QuitEvent) {
		if trayMgr != nil {
			trayMgr.Destroy()
		}
		_ = app.Close()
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
		mygo.Updater.ConfirmStart()
		if v := mygo.Updater.RolledBack(); v != "" {
			log.Printf("updater: rolled back failed update v%s", strings.TrimPrefix(strings.TrimPrefix(v, "v"), "V"))
		}

		mygo.App.SetMenu(buildAppMenu())

		app.SetUpdateHooks(&uiapp.UpdateHooks{
			Version:            mygo.App.Version,
			Enabled:            mygo.Updater.Enabled,
			AvailableVersion:   updater.AvailableVersion,
			LastCheck:          updater.LastCheck,
			AutomaticChecks:    updater.AutomaticChecks,
			SetAutomaticChecks: updater.SetAutomaticChecks,
			CheckForUpdates:    updater.CheckForUpdates,
			OnChange:           updater.OnChange,
		})

		ctrl.Start()

		mainWin = mygo.NewWindow(mygo.WindowOptions{
			Title:         "Xiaomi Remote",
			Width:         1060,
			Height:        760,
			MinWidth:      900,
			MinHeight:     620,
			TitleBarStyle: mygo.TitleBarHiddenInset,
			StateKey:      "main",
			Content:       ui.View(app.View),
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
		trayMgr, err = newTrayManager(ctrl, showMainWindow, requestQuit, &trayUpdateHooks{
			availableVersion: updater.AvailableVersion,
			checkForUpdates:  updater.CheckForUpdates,
			onChange:         updater.OnChange,
		})
		if err != nil {
			log.Printf("menu bar tray unavailable: %v", err)
		}
	})

	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
