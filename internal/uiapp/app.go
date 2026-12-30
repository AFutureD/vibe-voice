// Package uiapp implements the craft-first macOS native MyGo 1.0 interface for Xiaomi Remote.
package uiapp

import (
	"fmt"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"xiaomi-remote/internal/atvv"
	"xiaomi-remote/internal/bridge"
	"xiaomi-remote/modules/stage3d"
)

// Page identifies one of the application views.
type Page string

const (
	PageHome       Page = "home"
	PageConnection Page = "connection"
	PageMapping    Page = "mapping"
	PageVoice      Page = "voice"
	PageRecordings Page = "recordings"
	PageStats      Page = "stats"
	PageSettings   Page = "settings"
)

type triggerSlot string

const (
	slotSingle triggerSlot = "single"
	slotDouble triggerSlot = "double"
	slotLong   triggerSlot = "long"
)

// UpdateHooks bridges MyGo's updater plugin and runtime version APIs into uiapp.
// All fields are optional and nil-safe so headless tests run cleanly without updater.Plugin.
type UpdateHooks struct {
	Version            func() string
	Enabled            func() bool
	AvailableVersion   func() string
	LastCheck          func() time.Time
	AutomaticChecks    func() bool
	SetAutomaticChecks func(bool)
	CheckForUpdates    func()
	OnChange           func(func()) func()
}

type updateState struct {
	Version          string
	Enabled          bool
	AvailableVersion string
	LastCheck        time.Time
	AutomaticChecks  bool
}

func updateStateEqual(a, b updateState) bool {
	return a.Version == b.Version &&
		a.Enabled == b.Enabled &&
		a.AvailableVersion == b.AvailableVersion &&
		a.LastCheck.Equal(b.LastCheck) &&
		a.AutomaticChecks == b.AutomaticChecks
}

func (h *UpdateHooks) snapshot() updateState {
	if h == nil {
		return updateState{}
	}
	var st updateState
	if h.Version != nil {
		st.Version = strings.TrimSpace(h.Version())
	}
	if h.Enabled != nil {
		st.Enabled = h.Enabled()
	}
	if h.AvailableVersion != nil {
		st.AvailableVersion = strings.TrimSpace(h.AvailableVersion())
	}
	if h.LastCheck != nil {
		st.LastCheck = h.LastCheck()
	}
	if h.AutomaticChecks != nil {
		st.AutomaticChecks = h.AutomaticChecks()
	}
	return st
}

// App holds the reactive UI state and delegates all actions to bridge.Controller.
type App struct {
	ctrl    *bridge.Controller
	initErr string
	updates *UpdateHooks

	stage3dMu      sync.Mutex
	stage3dFactory Stage3DFactory
	stage3dCtrl    *Stage3DController

	// Reactive signals (mutated only on UI thread via handlers or c.Post).
	snap                 *ui.Signal[bridge.Snapshot]
	updateState          *ui.Signal[updateState]
	page                 *ui.Signal[Page]
	selectedButton       *ui.Signal[atvv.RemoteButton]
	speedExpanded        *ui.Signal[bool]
	connAdvancedExpanded *ui.Signal[bool]
	voiceScratchpad      *ui.Signal[string]
	importJSON           *ui.Signal[string]
	importExpanded       *ui.Signal[bool]
	importFeedbackEN     *ui.Signal[string]
	importFeedbackZH     *ui.Signal[string]
	importIsError        *ui.Signal[bool]
	holdTalkActive       *ui.Signal[bool]
	previewUnpaired      *ui.Signal[bool]
	previewVoiceWaveform *ui.Signal[bool]
	previewVoiceStarted  time.Time

	sysLocale string
}

// New constructs an App backed by ctrl. initErr may contain a non-fatal startup warning.
func New(ctrl *bridge.Controller, initErr string) *App {
	var initial bridge.Snapshot
	if ctrl != nil {
		initial = ctrl.Snapshot()
	} else {
		initial = bridge.Snapshot{
			Phase:         bridge.PhaseStopped,
			Waveform:      make([]float32, bridge.WaveformBars),
			ActiveButtons: make(map[atvv.RemoteButton]bool),
		}
	}

	return &App{
		ctrl:                 ctrl,
		initErr:              initErr,
		snap:                 ui.NewSignalFunc(initial, nil),
		updateState:          ui.NewSignalFunc(updateState{}, updateStateEqual),
		page:                 ui.NewSignal(PageHome),
		selectedButton:       ui.NewSignal(atvv.ButtonPower),
		speedExpanded:        ui.NewSignal(false),
		connAdvancedExpanded: ui.NewSignal(false),
		voiceScratchpad:      ui.NewSignal(""),
		importJSON:           ui.NewSignal(""),
		importExpanded:       ui.NewSignal(false),
		importFeedbackEN:     ui.NewSignal(""),
		importFeedbackZH:     ui.NewSignal(""),
		importIsError:        ui.NewSignal(false),
		holdTalkActive:       ui.NewSignal(false),
		previewUnpaired:      ui.NewSignal(false),
		previewVoiceWaveform: ui.NewSignal(false),
	}
}

// SetStage3DFactory injects the native 3D Metal stage constructor (e.g. stage3d.NewStage).
// Leaving it nil (such as in headless tests) gracefully falls back to the embedded 2D render.
func (a *App) SetStage3DFactory(factory func() (stage3d.Stage, error)) *App {
	a.stage3dMu.Lock()
	a.stage3dFactory = factory
	if a.stage3dCtrl != nil {
		_ = a.stage3dCtrl.Close()
		a.stage3dCtrl = nil
	}
	a.stage3dMu.Unlock()
	return a
}

// Close releases any native GPU 3D stage resources owned by App. Safe to call multiple times.
func (a *App) Close() error {
	a.stage3dMu.Lock()
	ctrl := a.stage3dCtrl
	a.stage3dCtrl = nil
	a.stage3dMu.Unlock()
	if ctrl != nil {
		return ctrl.Close()
	}
	return nil
}

func (a *App) stage3D() *Stage3DController {
	a.stage3dMu.Lock()
	defer a.stage3dMu.Unlock()
	if a.stage3dCtrl == nil {
		a.stage3dCtrl = NewStage3DController(a.stage3dFactory)
	}
	return a.stage3dCtrl
}

// SetPreviewUnpaired toggles the diagnostic Unpaired Pairing Guidance preview on the Home stage.
func (a *App) SetPreviewUnpaired(on bool) {
	a.previewUnpaired.Set(on)
	if a.stage3dCtrl != nil {
		a.stage3dCtrl.MarkDirty()
	}
}

// SetPreviewVoiceWaveform toggles the diagnostic live Apple Voice Memos waveform preview.
func (a *App) SetPreviewVoiceWaveform(on bool) {
	if on {
		a.previewVoiceStarted = time.Now()
	}
	a.previewVoiceWaveform.Set(on)
	if a.stage3dCtrl != nil {
		a.stage3dCtrl.MarkDirty()
	}
}

// SetUpdateHooks configures optional software-update hooks for the Settings view.
// Safe to leave unset (nil) when updater.Plugin is not registered.
func (a *App) SetUpdateHooks(hooks *UpdateHooks) *App {
	a.updates = hooks
	a.updateState.Set(hooks.snapshot())
	return a
}

// lang reads the current effective UI language reactively from snap.Settings.Language.
func (a *App) lang() string {
	return effectiveLang(a.snap.Get().Settings.Language, a.sysLocale)
}

// langPeek reads the current effective UI language without subscribing (for handlers/Draw).
func (a *App) langPeek() string {
	return effectiveLang(a.snap.Peek().Settings.Language, a.sysLocale)
}

// t returns a reactive bilingual string getter for use in ui.Text / ui.Button / Label bindings.
func (a *App) t(en, zh string) func() string {
	return func() string {
		return tr(a.lang(), en, zh)
	}
}

// navigateTo switches the active page and performs page-entry hooks (e.g. refreshing permissions).
func (a *App) navigateTo(target Page) {
	a.page.Set(target)
	if (target == PageSettings || target == PageMapping) && a.ctrl != nil {
		a.ctrl.RefreshPermissions()
	}
}

// setImportFeedback updates bilingual import/export status feedback.
func (a *App) setImportFeedback(isErr bool, en, zh string) {
	a.importIsError.Set(isErr)
	a.importFeedbackEN.Set(en)
	a.importFeedbackZH.Set(zh)
}

// View mounts the retained MyGo 1.0 view tree. Runs ONCE when the window opens.
func (a *App) View() {
	c := ui.Current()
	a.sysLocale = c.Locale()

	// Subscribe to controller snapshots and marshal updates safely onto the UI thread:
	// - Skip main-thread wakeups completely while the window is hidden in the Menu Bar,
	//   resyncing immediately once the window becomes visible again.
	// - Coalesce rapid snapshot bursts into at most one in-flight c.Post callback.
	var (
		disposed         atomic.Bool
		winHidden        atomic.Bool
		dirtyWhileHidden atomic.Bool
		pendingMu        sync.Mutex
		pendingSnap      bridge.Snapshot
		hasPending       bool
		postQueued       bool
	)
	ui.OnCleanup(func() {
		disposed.Store(true)
		_ = a.Close()
	})
	if a.ctrl != nil {
		hiddenReader := c.WindowHidden()
		winHidden.Store(hiddenReader.Peek())
		ui.Watch(hiddenReader.Get, func(hidden, _ bool) {
			winHidden.Store(hidden)
			if !hidden && dirtyWhileHidden.Swap(false) && !disposed.Load() {
				a.snap.Set(a.ctrl.Snapshot())
			}
		})

		unsub := a.ctrl.Subscribe(func(snap bridge.Snapshot) {
			if disposed.Load() {
				return
			}
			if winHidden.Load() {
				dirtyWhileHidden.Store(true)
				return
			}
			pendingMu.Lock()
			pendingSnap = snap
			hasPending = true
			if postQueued {
				pendingMu.Unlock()
				return
			}
			postQueued = true
			pendingMu.Unlock()

			c.Post(func() {
				pendingMu.Lock()
				next := pendingSnap
				apply := hasPending
				hasPending = false
				postQueued = false
				pendingMu.Unlock()

				if apply && !disposed.Load() {
					if winHidden.Load() {
						dirtyWhileHidden.Store(true)
						return
					}
					a.snap.Set(next)
				}
			})
		})
		ui.OnCleanup(unsub)
		// Sync any snapshot produced between New() and View() mount.
		c.Post(func() {
			if !disposed.Load() {
				a.snap.Set(a.ctrl.Snapshot())
			}
		})
	}
	if a.updates != nil {
		hooks := a.updates
		if hooks.OnChange != nil {
			unsubUpdates := hooks.OnChange(func() {
				if disposed.Load() {
					return
				}
				next := hooks.snapshot()
				c.Post(func() {
					if !disposed.Load() {
						a.updateState.Set(next)
					}
				})
			})
			if unsubUpdates != nil {
				ui.OnCleanup(unsubUpdates)
			}
		}
		// Sync any updater state produced between SetUpdateHooks() and View() mount.
		c.Post(func() {
			if !disposed.Load() {
				a.updateState.Set(hooks.snapshot())
			}
		})
	}

	// Register ⌘1–⌘6 navigation shortcuts.
	ui.Shortcut(ui.Cmd, ui.Key1, func() { a.navigateTo(PageHome) })
	ui.Shortcut(ui.Cmd, ui.Key2, func() { a.navigateTo(PageMapping) })
	ui.Shortcut(ui.Cmd, ui.Key3, func() { a.navigateTo(PageVoice) })
	ui.Shortcut(ui.Cmd, ui.Key4, func() { a.navigateTo(PageRecordings) })
	ui.Shortcut(ui.Cmd, ui.Key5, func() { a.navigateTo(PageStats) })
	ui.Shortcut(ui.Cmd, ui.Key6, func() { a.navigateTo(PageSettings) })

	// Toast viewport positioned cleanly at bottom-right.
	ui.ToastViewport(func(v ui.Element) {
		v.Style(s.AlignSelf(s.End), s.Margin(0, 20, 20, 0))
	})

	ui.Row().Style(stRootRow).Children(func() {
		a.sidebarView(c)
		a.mainContentView(c)
	})
}

const (
	// sidebarTitleBarBottomGap is the vertical clearance below the macOS traffic
	// lights (TitleBar.Bottom) before the sidebar brand header begins.
	sidebarTitleBarBottomGap float32 = 12
	// sidebarTitleBarFullscreenInset is the compact top inset used when window
	// controls are hidden (full screen or headless).
	sidebarTitleBarFullscreenInset float32 = 16
)

func sidebarTitleBarClearance(b ui.TitleBar) float32 {
	if b.Bottom > 0 {
		return b.Bottom + sidebarTitleBarBottomGap
	}
	if b.Height > 0 {
		return max(b.Height, sidebarTitleBarFullscreenInset)
	}
	return sidebarTitleBarFullscreenInset
}

func (a *App) sidebarView(c *ui.Context) {
	titleBar := c.TitleBar()
	ui.Column().Style(stSidebar).Children(func() {
		// Draggable top titlebar clearance for macOS traffic lights (TitleBarHiddenInset).
		// Anchors to TitleBar.Bottom (actual bottom edge of the traffic lights, per MyGo docs)
		// rather than TitleBar.Height (which includes empty NSToolbar chrome up to 52–66 DIP
		// on macOS Sequoia/Tahoe), leaving a crisp 12 DIP layout gap (~14–16pt visual breathing
		// room) below the traffic lights while keeping the entire top band draggable.
		ui.Box().DragWindow().Style(
			stSidebarTitleBarDrag,
			s.Height(func() float32 {
				return sidebarTitleBarClearance(titleBar.Get())
			}),
		)

		ui.Column().Style(stSidebarBody).Children(func() {
			// App brand header (non-interactive; also acts as a window drag handle).
			ui.Row().DragWindow().Style(s.Gap(8), s.Align(s.Center), s.Padding(0, 6, 6, 6)).Children(func() {
				kColorIcon(kubaiColorBrandOrange, 20)
				ui.Text("Xiaomi Remote").Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text))
			})

			// Interactive connection status & battery indicator card -> opens PageConnection
			isConnActive := func() bool { return a.page.Get() == PageConnection }
			ui.ButtonBase().
				Label(a.t("Remote Connection", "遥控器连接")).
				Tooltip(a.t("Remote Connection", "遥控器连接")).
				Style(
					stSidebarStatusCard,
					s.When(func() bool { return !isConnActive() }, s.Hover(stSidebarStatusCardHover)),
					s.Checked(stSidebarStatusCardActive),
				).
				Checked(isConnActive).
				OnClick(func() { a.navigateTo(PageConnection) }).
				Children(func() {
					ui.Row().Style(s.Gap(7), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
						ui.Box().Style(stDotBase, s.Background(func() s.Color {
							snap := a.snap.Get()
							switch snap.Phase {
							case bridge.PhaseReady:
								return colorSuccessFg
							case bridge.PhaseScanning, bridge.PhaseConnecting, bridge.PhaseDiscovering, bridge.PhaseAwaitingCaps, bridge.PhaseWaitingReconnect:
								return colorWarnFg
							case bridge.PhaseBluetoothUnavailable:
								return colorDangerFg
							default:
								if snap.LastError != "" {
									return colorDangerFg
								}
								return s.Palette.TextMuted
							}
						}))
						ui.Text(func() string {
							return formatPhase(a.lang(), a.snap.Get().Phase)
						}).Style(
							s.FontSize(12),
							s.FontWeight(s.Semibold),
							s.MinWidth(0),
							s.SingleLine(true),
							s.TextColor(func() s.Color {
								if isConnActive() {
									return colorAccentFg
								}
								return s.Palette.Text
							}),
						)
					})

					ui.Row().Style(s.Gap(5), s.Align(s.Center), s.NoShrink(true)).Children(func() {
						ui.Show(func() bool {
							return a.snap.Get().ConnectedDevice != nil
						}, func() {
							ui.Row().
								Tooltip(func() string {
									dev := a.snap.Get().ConnectedDevice
									if dev == nil {
										return ""
									}
									return formatPowerState(a.lang(), dev.PowerState)
								}).
								Style(s.Gap(3.5), s.Align(s.Center), s.NoShrink(true)).
								Children(func() {
									kReactiveIcon(func() *ui.SVG {
										dev := a.snap.Get().ConnectedDevice
										if dev == nil {
											return kubaiBatteryEmpty
										}
										return batteryIconSVG(dev.BatteryLevel, dev.PowerState)
									}, 14, func() s.Color {
										dev := a.snap.Get().ConnectedDevice
										if dev == nil {
											return s.Palette.TextMuted
										}
										return batteryIconColor(dev.BatteryLevel, dev.PowerState)
									})
									ui.Text(func() string {
										dev := a.snap.Get().ConnectedDevice
										if dev == nil || dev.BatteryLevel < 0 {
											return "—"
										}
										return fmt.Sprintf("%d%%", dev.BatteryLevel)
									}).Style(
										s.FontSize(11.5),
										s.FontWeight(s.Semibold),
										s.FontFeatures("tnum"),
										s.TextColor(s.Palette.Text),
									)
								})
						})

						kDynIcon(kubaiChevronRight, 12, func() s.Color {
							if isConnActive() {
								return colorAccentFg
							}
							return s.Palette.TextMuted
						})
					})
				})

			ui.Divider()

			// 6 Navigation Items (⌘1–⌘6 keyboard shortcuts remain active silently)
			ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Role(ui.RoleNavigation).Children(func() {
				a.navItem(PageHome, kubaiHome, "Home", "主页")
				a.navItem(PageMapping, kubaiGamepad, "Button Mapping", "按键映射")
				a.navItem(PageVoice, kubaiAudioLines, "Voice Input", "语音输入")
				a.navItem(PageRecordings, kubaiDisc, "Recordings", "本地录音")
				a.navItem(PageStats, kubaiChartBar, "Statistics", "使用统计")
				a.navItem(PageSettings, kubaiSettings, "Settings & Logs", "设置与日志")
			})

			ui.Spacer()

			// Bottom Voice Status: crisp hairline divider + borderless quiet status row when idle
			ui.Divider()
			ui.Column().Style(
				s.Width(s.Fill),
				s.Radius(9),
				s.Padding(8, 8),
				s.Gap(3),
				s.Background(func() s.Color {
					snap := a.snap.Get()
					switch snap.VoiceWarning {
					case "critical":
						return colorDangerBg
					case "warning":
						return colorWarnBg
					default:
						if snap.VoiceStreaming {
							return colorMiOrangeSoft
						}
						return s.Transparent
					}
				}),
			).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
					ui.Row().Style(s.Gap(6), s.Align(s.Center), s.MinWidth(0)).Children(func() {
						kDynIcon(kubaiMic, 13, func() s.Color {
							snap := a.snap.Get()
							switch snap.VoiceWarning {
							case "critical":
								return colorDangerFg
							case "warning":
								return colorWarnFg
							default:
								if snap.VoiceStreaming {
									return colorMiOrange
								}
								return s.Palette.TextMuted
							}
						})
						ui.Text(a.t("Voice Channel", "语音通道")).Style(s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted))
					})
					ui.Text(func() string {
						snap := a.snap.Get()
						lang := a.lang()
						if !snap.VoiceStreaming {
							return tr(lang, "Idle", "空闲")
						}
						dur := fmt.Sprintf("%.1fs", snap.VoiceDurationSec)
						switch snap.VoiceWarning {
						case "critical":
							return fmt.Sprintf(tr(lang, "%s • Limit!", "%s • 超时!"), dur)
						case "warning":
							return fmt.Sprintf(tr(lang, "%s • 60s", "%s • 60s"), dur)
						default:
							return fmt.Sprintf(tr(lang, "Streaming %s", "传输 %s"), dur)
						}
					}).Style(
						s.FontSize(11.5),
						s.FontWeight(s.Semibold),
						s.NoShrink(true),
						s.TextColor(func() s.Color {
							snap := a.snap.Get()
							switch snap.VoiceWarning {
							case "critical":
								return colorDangerFg
							case "warning":
								return colorWarnFg
							default:
								if snap.VoiceStreaming {
									return colorMiOrange
								}
								return s.Palette.TextMuted
							}
						}),
					)
				})
			})
		})
	})
}

func (a *App) navItem(target Page, icon *ui.SVG, labelEN, labelZH string) {
	isActive := func() bool { return a.page.Get() == target }
	ui.ButtonBase().
		Style(
			stNavItem,
			s.When(func() bool { return !isActive() }, s.Hover(s.Background(colorNavHoverBg))),
			s.When(isActive, stNavItemActive),
		).
		Selected(isActive).
		OnClick(func() { a.navigateTo(target) }).
		Children(func() {
			kDynIcon(icon, 15, func() s.Color {
				if isActive() {
					return s.Palette.AccentText
				}
				return s.Palette.TextMuted
			})
			ui.Text(a.t(labelEN, labelZH)).Style(
				s.FontSize(12.5),
				s.FontWeight(func() s.Weight {
					if isActive() {
						return s.Semibold
					}
					return s.Medium
				}),
				s.TextColor(func() s.Color {
					if isActive() {
						return s.Palette.AccentText
					}
					return s.Palette.Text
				}),
				s.Grow(1),
				s.MinWidth(0),
				s.NoWrap(true),
			)
		})
}

func (a *App) initErrBanner(topMargin float32) {
	if a.initErr == "" {
		return
	}
	ui.Row().Style(stBannerDanger, s.Margin(topMargin, 24, 0, 24)).Children(func() {
		kIcon(kubaiTriangleAlert, 15, colorDangerFg)
		ui.Text(a.initErr).Style(s.FontSize(12), s.TextColor(colorDangerFg), s.Grow(1))
	})
}

func (a *App) mainContentView(c *ui.Context) {
	ui.Column().Style(stMainArea).Role(ui.RoleMain).Children(func() {
		// Mount a fresh ScrollView per scrollable tab so switching tabs always resets scroll position to top (y=0).
		// PageHome and PageMapping own their own fixed full-viewport stages.
		ui.DynamicOn(a.page.Get, func(p Page) {
			if p == PageHome {
				// Full-bleed studio stage with a subtle 28 DIP transparent top window-drag overlay
				// so the user can drag the window from the top of the right pane without blocking
				// 3D remote orbiting below.
				ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.Position(s.Relative)).Children(func() {
					a.initErrBanner(32)
					ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).Children(func() {
						a.pageHome(c)
					})
					ui.Box().DragWindow().Style(stHomeDragOverlay)
				})
				return
			}

			if p == PageMapping {
				// PageMapping has 20 DIP top padding above its header row (which also acts as a
				// DragWindow handle on empty space). Using a 20 DIP top overlay preserves full
				// vertical height for the fixed 2D remote pedestal at MinHeight=620 without
				// blocking any header controls.
				ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.Position(s.Relative), s.Overflow(s.Clip)).Children(func() {
					a.initErrBanner(24)
					ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
						a.pageMapping(c)
					})
					ui.Box().DragWindow().Style(stMappingDragOverlay)
				})
				return
			}

			// Dedicated 28 DIP top window-drag strip sitting outside ScrollView so it stays
			// pinned at the top edge while scrolling and never overlaps page header controls.
			ui.Box().DragWindow().Style(stMainDragBar)
			a.initErrBanner(4)

			ui.ScrollView().Style(stPageScroll).Children(func() {
				switch p {
				case PageConnection:
					a.pageConnection(c)
				case PageVoice:
					a.pageVoice(c)
				case PageRecordings:
					a.pageRecordings(c)
				case PageStats:
					a.pageStats(c)
				case PageSettings:
					a.pageSettings(c)
				default:
					a.pageConnection(c)
				}
			})
		})
	})
}

// syncedSwitch binds a native ui.Switch to a boolean derived from a.snap without feedback loops.
func (a *App) syncedSwitch(
	labelFn func() string,
	getter func(bridge.Snapshot) bool,
	onChange func(bool),
) ui.Element {
	local := ui.NewSignal(getter(a.snap.Peek()))

	ui.Watch(func() bool {
		return getter(a.snap.Get())
	}, func(v, _ bool) {
		if local.Peek() != v {
			local.Set(v)
		}
	})

	initialized := false
	ui.Watch(local.Get, func(v, _ bool) {
		if !initialized {
			initialized = true
			return
		}
		if getter(a.snap.Peek()) != v {
			onChange(v)
		}
	})

	return ui.Switch(local, "").Label(labelFn)
}

// syncedUpdateSwitch binds a native ui.Switch to a boolean derived from a.updateState without feedback loops.
func (a *App) syncedUpdateSwitch(
	labelFn func() string,
	getter func(updateState) bool,
	onChange func(bool),
) ui.Element {
	local := ui.NewSignal(getter(a.updateState.Peek()))

	ui.Watch(func() bool {
		return getter(a.updateState.Get())
	}, func(v, _ bool) {
		if local.Peek() != v {
			local.Set(v)
		}
	})

	initialized := false
	ui.Watch(local.Get, func(v, _ bool) {
		if !initialized {
			initialized = true
			return
		}
		if getter(a.updateState.Peek()) != v {
			onChange(v)
		}
	})

	return ui.Switch(local, "").Label(labelFn)
}

// syncedStepSlider binds a native ui.StepSlider to an integer value derived from a.snap.
func (a *App) syncedStepSlider(
	labelFn func() string,
	lo, hi, step float64,
	getter func(bridge.Snapshot) int,
	onChange func(int),
) ui.Element {
	local := ui.NewSignal(float64(getter(a.snap.Peek())))

	ui.Watch(func() int {
		return getter(a.snap.Get())
	}, func(v, _ int) {
		fv := float64(v)
		if local.Peek() != fv {
			local.Set(fv)
		}
	})

	initialized := false
	ui.Watch(local.Get, func(v, _ float64) {
		if !initialized {
			initialized = true
			return
		}
		iv := int(v + 0.5)
		if getter(a.snap.Peek()) != iv {
			onChange(iv)
		}
	})

	return ui.StepSlider(local, lo, hi, step).Label(labelFn)
}

// syncedSlider binds a smooth native ui.Slider (no tick marks) to an integer value derived from a.snap,
// optionally snapping emitted changes to multiples of snapStep.
func (a *App) syncedSlider(
	labelFn func() string,
	lo, hi float64,
	snapStep int,
	getter func(bridge.Snapshot) int,
	onChange func(int),
) ui.Element {
	local := ui.NewSignal(float64(getter(a.snap.Peek())))

	ui.Watch(func() int {
		return getter(a.snap.Get())
	}, func(v, _ int) {
		fv := float64(v)
		if local.Peek() != fv {
			local.Set(fv)
		}
	})

	initialized := false
	ui.Watch(local.Get, func(v, _ float64) {
		if !initialized {
			initialized = true
			return
		}
		iv := int(math.Round(v))
		if snapStep > 1 {
			iv = int(math.Round(v/float64(snapStep))) * snapStep
		}
		if iv < int(lo) {
			iv = int(lo)
		}
		if iv > int(hi) {
			iv = int(hi)
		}
		if getter(a.snap.Peek()) != iv {
			onChange(iv)
		}
	})

	return ui.Slider(local, lo, hi).Label(labelFn)
}

// pageHeader renders a consistent page heading row.
// Non-interactive empty space and heading text also act as a subtle window drag handle;
// interactive trailing controls receive clicks normally.
func (a *App) pageHeader(titleEN, titleZH string, trailing func()) {
	ui.Row().DragWindow().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12)).Children(func() {
		ui.Text(a.t(titleEN, titleZH)).Style(stPageTitle, s.Grow(1), s.MinWidth(0)).Role(ui.RoleHeading)
		if trailing != nil {
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(trailing)
		}
	})
}
