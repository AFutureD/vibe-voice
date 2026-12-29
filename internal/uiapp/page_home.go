package uiapp

import (
	"math"
	"sort"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"xiaomi-remote/internal/atvv"
	"xiaomi-remote/internal/bridge"
	"xiaomi-remote/modules/ble"
)

func (a *App) isHomePaired(snap bridge.Snapshot) bool {
	if a.previewUnpaired.Get() {
		return false
	}
	return snap.Phase == bridge.PhaseReady && snap.ConnectedDevice != nil
}

func (a *App) isHomePairedPeek(snap bridge.Snapshot) bool {
	if a.previewUnpaired.Peek() {
		return false
	}
	return snap.Phase == bridge.PhaseReady && snap.ConnectedDevice != nil
}

func (a *App) isHomeVoiceActive(snap bridge.Snapshot) bool {
	return snap.VoiceStreaming || a.previewVoiceWaveform.Get()
}

func (a *App) isHomeVoiceActivePeek(snap bridge.Snapshot) bool {
	return snap.VoiceStreaming || a.previewVoiceWaveform.Peek()
}

func activeButtonsKey(btns map[atvv.RemoteButton]bool) string {
	if len(btns) == 0 {
		return ""
	}
	keys := make([]string, 0, len(btns))
	for k, down := range btns {
		if down {
			keys = append(keys, string(k))
		}
	}
	sort.Strings(keys)
	return strings.Join(keys, ",")
}

func firstActiveButton(btns map[atvv.RemoteButton]bool) (atvv.RemoteButton, bool) {
	if len(btns) == 0 {
		return "", false
	}
	keys := make([]string, 0, len(btns))
	for k, down := range btns {
		if down {
			keys = append(keys, string(k))
		}
	}
	if len(keys) == 0 {
		return "", false
	}
	sort.Strings(keys)
	return atvv.RemoteButton(keys[0]), true
}

// pageHome renders the minimalist sculptural 3D Home Stage.
// STRICT DESIGN RULE: ZERO traditional UI buttons on the Home page.
// The 3D remote is a pure hardware digital twin: button highlights come exclusively from real hardware state.
func (a *App) pageHome(c *ui.Context) {
	_ = c
	stageCtrl := a.stage3D()
	stageCtrl.MarkDirty()

	ui.Column().
		Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Position(s.Relative),
			s.Overflow(s.Clip),
			s.Background(colorCanvasBg),
		).
		Draw(func(p *ui.Painter, r ui.Rect) {
			snap := a.snap.Peek()
			paired := a.isHomePairedPeek(snap)
			voiceActive := a.isHomeVoiceActivePeek(snap)

			// Subtle Apple hardware studio radial glow behind the floating 3D remote.
			p.FillRadialGradient(r, ui.RadialGradient{
				Center: ui.Point{X: 0.50, Y: 0.48},
				Radius: max(r.W, r.H) * 0.56,
				Stops: []ui.GradientStop{
					{Color: colorHomeStudioCenter, At: 0},
					{Color: s.Transparent, At: 1},
				},
			}, 0)

			if !paired {
				p.FillRadialGradient(r, ui.RadialGradient{
					Center: ui.Point{X: 0.50, Y: 0.56},
					Radius: max(r.W, r.H) * 0.36,
					Stops: []ui.GradientStop{
						{Color: colorHomeStudioWarmHalo, At: 0},
						{Color: s.Transparent, At: 1},
					},
				}, 0)
			} else if voiceActive {
				p.FillRadialGradient(r, ui.RadialGradient{
					Center: ui.Point{X: 0.50, Y: 0.72},
					Radius: max(r.W, r.H) * 0.40,
					Stops: []ui.GradientStop{
						{Color: colorHomeStudioVoiceHalo, At: 0},
						{Color: s.Transparent, At: 1},
					},
				}, 0)
			}
		}).
		Children(func() {
			// 1. Top Pairing Guidance (ONLY shown in Unpaired state; Paired Home is a pure 3D showcase).
			ui.Show(func() bool {
				return !a.isHomePaired(a.snap.Get())
			}, func() {
				ui.Row().Style(
					s.Width(s.Fill),
					s.Padding(22, 28, 4, 28),
					s.Align(s.Start),
					s.Justify(s.SpaceBetween),
					s.Gap(16),
					s.NoShrink(true),
				).Children(func() {
					// Unpaired / Disconnected: whisper-quiet pairing guidance typography
					ui.Column().Style(s.Gap(5), s.MinWidth(0)).Children(func() {
						ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
							ui.Box().Style(stDotBase, s.Background(func() s.Color {
								snap := a.snap.Get()
								if !a.previewUnpaired.Get() && (snap.AdapterState == ble.AdapterPoweredOff || snap.AdapterState == ble.AdapterUnauthorized || snap.AdapterState == ble.AdapterUnsupported) {
									return colorDangerFg
								}
								return colorMiOrange
							}))
							ui.Text(func() string {
								snap := a.snap.Get()
								lang := a.lang()
								if !a.previewUnpaired.Get() {
									switch snap.AdapterState {
									case ble.AdapterPoweredOff:
										return tr(lang, "Turn on System Bluetooth", "请开启系统蓝牙")
									case ble.AdapterUnauthorized:
										return tr(lang, "Allow Bluetooth Access in System Settings", "请在系统设置中允许蓝牙权限")
									case ble.AdapterUnsupported:
										return tr(lang, "Bluetooth Unavailable", "当前设备不支持蓝牙")
									}
								}
								return tr(lang, "Hold Home + Menu for 3s to pair", "按住 主页 + 菜单 3 秒配对")
							}).Style(
								s.FontSize(15.5),
								s.FontWeight(s.Semibold),
								s.TextColor(s.Palette.Text),
							)
						})

						ui.Text(func() string {
							snap := a.snap.Get()
							lang := a.lang()
							if a.previewUnpaired.Get() {
								return tr(lang, "Pairing guidance preview · Orange keys pulsing", "未配对引导预览 · 主页与菜单键脉冲提示")
							}
							switch snap.AdapterState {
							case ble.AdapterPoweredOff:
								return tr(lang, "Enable Bluetooth in macOS Control Center or System Settings", "请在 macOS 控制中心或系统设置中开启蓝牙")
							case ble.AdapterUnauthorized:
								return tr(lang, "System Settings › Privacy & Security › Bluetooth", "系统设置 › 隐私与安全性 › 蓝牙")
							}
							if snap.Phase == bridge.PhaseScanning || snap.Phase == bridge.PhaseConnecting || snap.Phase == bridge.PhaseWaitingReconnect {
								return formatStatusMessage(lang, snap)
							}
							return tr(lang, "Release when the bottom indicator flashes · Connects automatically", "底部指示灯闪烁后松手 · 将自动发现并连接")
						}).Style(
							s.FontSize(12),
							s.TextColor(s.Palette.TextMuted),
							s.Padding(0, 0, 0, 16),
						)
					})
				})
			})

			// Top-right subtle non-interactive feedback pill ONLY while a physical hardware key is pressed.
			ui.Show(func() bool {
				_, ok := firstActiveButton(a.snap.Get().ActiveButtons)
				return ok
			}, func() {
				ui.Box().Style(
					s.Position(s.Absolute),
					s.Top(20),
					s.Right(24),
				).Children(func() {
					ui.Text(func() string {
						if btn, ok := firstActiveButton(a.snap.Get().ActiveButtons); ok {
							return formatButtonName(a.lang(), btn)
						}
						return ""
					}).Style(stPillOrange, s.NoShrink(true))
				})
			})

			// 2. Center Interactive 360° 3D RC003 Product Stage (zero-copy Metal IOSurface -> native.Texture)
			// Pure hardware digital twin: pointer gestures ONLY orbit/zoom/reset the 3D object; never highlight buttons.
			var stageEl ui.Element
			ui.Box().Ref(&stageEl).
				Style(
					s.Grow(1),
					s.Width(s.Fill),
					s.MinHeight(260),
					s.Cursor(s.CursorGrab),
					s.Pressed(s.Cursor(s.CursorGrabbing)),
				).
				Draw(func(p *ui.Painter, r ui.Rect) {
					if r.W < 16 || r.H < 16 {
						return
					}
					stageCtrl.SetViewport(r.W, r.H)

					now := p.Now()
					snap := a.snap.Peek()
					paired := a.isHomePairedPeek(snap)
					voiceActive := a.isHomeVoiceActivePeek(snap)
					var voiceLvl float64
					if voiceActive {
						wt := a.readWaveformTelemetry(now)
						if wt.BarCount > 0 {
							voiceLvl = float64(wt.Bars[bridge.WaveformBars-1])
						} else {
							voiceLvl = float64(snap.VoiceRMS)
						}
					}

					scale := float64(p.Scale())
					if scale <= 0 {
						scale = 2.0
					}
					in := StageInput{
						Connected:     paired,
						PairingGuide:  !paired,
						VoiceActive:   voiceActive,
						VoiceLevel:    voiceLvl,
						ActiveButtons: snap.ActiveButtons,
						ReduceMotion:  p.ReduceMotion(),
						DarkMode:      p.Theme().Dark,
						WidthPx:       int(math.Round(float64(r.W) * scale)),
						HeightPx:      int(math.Round(float64(r.H) * scale)),
					}

					nativeOK, stillActive := stageCtrl.RenderFrame(now, in)
					// Request 60fps ONLY while physics inertia, reset spring, pairing pulse, or voice glow is active.
					// When paired & resting, stillActive == false -> 0.0% idle CPU & GPU!
					if stillActive {
						p.AnimationFrameRate(60)
					}

					if nativeOK {
						if tex := stageCtrl.Texture(); tex != nil {
							p.Image(tex, r, ui.Contain)
							return
						}
					}

					// Graceful 2D studio fallback (headless ui.NewTester or non-macOS).
					a.paintStage2DFallback(p, r, now, in)
				}).
				OnPointer(func(ev ui.PointerEvent) {
					now := time.Now()
					switch ev.Kind {
					case ui.PointerPress:
						if ev.Button != 0 {
							return
						}
						if stageCtrl.BeginDrag(ev.X, ev.Y, ev.Clicks, now) {
							stageEl.Repaint()
						}
					case ui.PointerMove:
						if stageCtrl.UpdateDrag(ev.X, ev.Y, now) {
							stageEl.Repaint()
						}
					case ui.PointerRelease, ui.PointerCancel:
						stageCtrl.EndDrag(ev.X, ev.Y, ev.Kind == ui.PointerCancel, now)
						stageEl.Repaint()
					}
				}).
				OnScroll(func(ev ui.ScrollEvent) bool {
					if stageCtrl.ApplyZoomDelta(ev.DY) {
						stageEl.Repaint()
						return true
					}
					return false
				}).
				OnPinch(func(ev ui.Pinch) {
					if stageCtrl.ApplyPinchScale(ev.Scale) {
						stageEl.Repaint()
					}
				})

			// Targeted reactive wake for 3D stage (0 idle repaints on unrelated snapshots!).
			type stageWatchKey struct {
				phase        bridge.LifecyclePhase
				connected    bool
				voice        bool
				activeBtns   string
				prevUnpaired bool
				prevWaveform bool
			}
			ui.Watch(func() stageWatchKey {
				snap := a.snap.Get()
				return stageWatchKey{
					phase:        snap.Phase,
					connected:    snap.ConnectedDevice != nil,
					voice:        snap.VoiceStreaming,
					activeBtns:   activeButtonsKey(snap.ActiveButtons),
					prevUnpaired: a.previewUnpaired.Get(),
					prevWaveform: a.previewVoiceWaveform.Get(),
				}
			}, func(_, _ stageWatchKey) {
				stageCtrl.MarkDirty()
				stageEl.Repaint()
			})

			// 3. Bottom Quiet Zone: Apple Voice Memos Live Waveform when speaking,
			// minimal pairing cue ONLY when unpaired; completely empty in Paired idle state!
			ui.Show(func() bool {
				snap := a.snap.Get()
				return a.isHomeVoiceActive(snap) || !a.isHomePaired(snap)
			}, func() {
				ui.Column().Style(
					s.Width(s.Fill),
					s.Padding(0, 28, 20, 28),
					s.Align(s.Center),
					s.NoShrink(true),
				).Children(func() {
					ui.Show(func() bool {
						return a.isHomeVoiceActive(a.snap.Get())
					}, func() {
						a.homeVoiceWaveformDock()
					}, func() {
						ui.Text(func() string {
							return tr(a.lang(),
								"Hold Home + Menu for 3s  ·  Drag to inspect",
								"长按 主页 + 菜单 3 秒配对  ·  拖动可旋转预览",
							)
						}).Style(
							s.FontSize(11.5),
							s.FontWeight(s.Medium),
							s.TextColor(colorHomeHintText),
						)
					})
				})
			})
		})
}

func (a *App) paintStage2DFallback(p *ui.Painter, r ui.Rect, now time.Time, in StageInput) {
	img, spec, err := loadRemoteAssets()
	if err != nil || img == nil || spec.Width <= 0 || spec.Height <= 0 {
		return
	}
	aspect := float32(spec.Width) / float32(spec.Height)
	drawH := max(float32(120), r.H-24)
	drawW := drawH * aspect
	if drawW > r.W-24 {
		drawW = r.W - 24
		drawH = drawW / aspect
	}
	dst := ui.Rect{
		X: r.X + (r.W-drawW)/2,
		Y: r.Y + (r.H-drawH)/2,
		W: drawW,
		H: drawH,
	}
	p.Image(img, dst, ui.Contain)

	// Highlight Home + Menu in orange when unpaired, or active/voice keys when paired.
	highlightBtn := func(btn atvv.RemoteButton, col s.Color, alpha float32) {
		anc, ok := spec.Buttons[btn]
		if !ok {
			return
		}
		cx := dst.X + float32(anc.CX)*dst.W
		cy := dst.Y + float32(anc.CY)*dst.H
		rx := max(float32(6), float32(anc.RX)*dst.W)
		ry := max(float32(6), float32(anc.RY)*dst.H)
		rad := min(rx, ry)
		p.Fill(ui.Rect{X: cx - rx, Y: cy - ry, W: rx * 2, H: ry * 2}, col.Alpha(alpha), rad)
	}

	if in.PairingGuide {
		alpha := float32(0.55)
		if !in.ReduceMotion {
			phase := 0.5 - 0.5*math.Cos(float64(now.UnixNano())*1e-9*2*math.Pi/1.9)
			alpha = float32(0.25 + 0.55*phase)
		}
		highlightBtn(atvv.ButtonHome, colorMiOrange, alpha)
		highlightBtn(atvv.ButtonMenu, colorMiOrange, alpha)
	}
	if in.VoiceActive {
		highlightBtn(atvv.ButtonVoice, colorWaveRecBar, 0.55)
	}
	for btn, down := range in.ActiveButtons {
		if down {
			highlightBtn(btn, colorMiOrange, 0.55)
		}
	}
}
