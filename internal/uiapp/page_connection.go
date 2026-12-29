package uiapp

import (
	"fmt"
	"sort"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"xiaomi-remote/internal/atvv"
	"xiaomi-remote/internal/bridge"
	"xiaomi-remote/modules/ble"
	"xiaomi-remote/modules/macos"
)

// unifiedDevice represents a single deduplicated remote entry merged from live BLE discovery
// and persisted KnownRemotes.
type unifiedDevice struct {
	Key        string
	ID         string
	Name       string
	Model      atvv.RemoteModel
	Saved      bool
	Discovered bool
	RSSI       int
	Admission  atvv.AdmissionResult
	Connected  bool
}

func normalizeDeviceKey(id string) string {
	return strings.ToUpper(strings.TrimSpace(id))
}

func mergeUnifiedDevices(snap bridge.Snapshot) []unifiedDevice {
	byKey := make(map[string]*unifiedDevice)
	order := make([]string, 0, len(snap.Discovered)+len(snap.Settings.KnownRemotes)+1)

	addOrGet := func(rawID string) *unifiedDevice {
		key := normalizeDeviceKey(rawID)
		if key == "" {
			return nil
		}
		if cur, ok := byKey[key]; ok {
			return cur
		}
		d := &unifiedDevice{Key: key, ID: rawID}
		byKey[key] = d
		order = append(order, key)
		return d
	}

	for _, disc := range snap.Discovered {
		d := addOrGet(disc.ID)
		if d == nil {
			continue
		}
		d.ID = disc.ID
		d.Discovered = true
		d.RSSI = disc.RSSI
		d.Admission = disc.Admission
		if disc.LocalName != "" {
			d.Name = disc.LocalName
		} else if disc.Name != "" && d.Name == "" {
			d.Name = disc.Name
		}
	}

	for _, saved := range snap.Settings.KnownRemotes {
		d := addOrGet(saved.ID)
		if d == nil {
			continue
		}
		d.Saved = true
		if saved.Model != "" && saved.Model != atvv.ModelUnknown {
			d.Model = saved.Model
		}
		if d.Name == "" && saved.Name != "" {
			d.Name = saved.Name
		}
		if !d.Discovered {
			d.Admission = atvv.AdmissionResult{
				Accepted: true,
				Reason:   atvv.AdmitKnownDevice,
			}
		}
	}

	if snap.ConnectedDevice != nil {
		if d := addOrGet(snap.ConnectedDevice.ID); d != nil {
			d.Connected = snap.Phase == bridge.PhaseReady
			if snap.ConnectedDevice.Model != "" && snap.ConnectedDevice.Model != atvv.ModelUnknown {
				d.Model = snap.ConnectedDevice.Model
			}
			if d.Name == "" && snap.ConnectedDevice.Name != "" {
				d.Name = snap.ConnectedDevice.Name
			}
		}
	}

	res := make([]unifiedDevice, 0, len(order))
	for _, k := range order {
		res = append(res, *byKey[k])
	}

	priority := func(d unifiedDevice) int {
		switch {
		case d.Connected:
			return 0
		case d.Saved:
			return 1
		case d.Admission.Accepted:
			return 2
		case !d.Admission.ForeignProduct:
			return 3
		default:
			return 4
		}
	}

	sort.SliceStable(res, func(i, j int) bool {
		pi, pj := priority(res[i]), priority(res[j])
		if pi != pj {
			return pi < pj
		}
		return false
	})
	return res
}

func (a *App) pageConnection(c *ui.Context) {
	ui.Column().Style(stPageContainer).Children(func() {
		a.pageHeader(
			"Connection & Audio",
			"连接与音频",
			nil,
		)

		// Bluetooth unavailable / unauthorized banner
		ui.Show(func() bool {
			st := a.snap.Get().AdapterState
			return st == ble.AdapterPoweredOff || st == ble.AdapterUnauthorized || st == ble.AdapterUnsupported
		}, func() {
			ui.Row().Style(stBannerDanger, s.Justify(s.SpaceBetween)).Children(func() {
				ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
					kIcon(kubaiBluetoothOff, 15, colorDangerFg)
					ui.Text(func() string {
						lang := a.lang()
						switch a.snap.Get().AdapterState {
						case ble.AdapterPoweredOff:
							return tr(lang, "Bluetooth Off", "蓝牙未开启")
						case ble.AdapterUnauthorized:
							return tr(lang, "Bluetooth Permission Required", "需要蓝牙权限")
						case ble.AdapterUnsupported:
							return tr(lang, "Bluetooth Unsupported", "不支持蓝牙")
						default:
							return formatAdapterState(lang, a.snap.Get().AdapterState)
						}
					}).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(colorDangerFg))
				})
				ui.ButtonBase().
					Label(a.t("Open Bluetooth Settings", "打开蓝牙设置")).
					Style(stActionChipBtn).
					OnClick(func() {
						if a.ctrl != nil {
							if err := a.ctrl.OpenSystemSettings("bluetooth"); err != nil {
								c.Toast(err.Error())
							}
						}
					}).
					Children(func() {
						ui.Text(a.t("Open Bluetooth Settings", "打开蓝牙设置")).Style(s.FontSize(12), s.FontWeight(s.Medium))
						kIcon(kubaiExternalLink, 12, s.Palette.TextMuted)
					})
			})
		})

		// Last error banner (non-empty LastError)
		ui.Show(func() bool {
			return a.snap.Get().LastError != ""
		}, func() {
			ui.Row().Style(stBannerWarn).Children(func() {
				kIcon(kubaiTriangleAlert, 15, colorWarnFg)
				ui.Text(func() string {
					return a.snap.Get().LastError
				}).Style(s.FontSize(12), s.TextColor(colorWarnFg), s.Grow(1))
			})
		})

		// Crisp Hero Remote Card
		a.heroRemoteCard(c)

		// Lower 2-column grid: Deduplicated Remotes | Visual Virtual Microphone Route & Gain
		ui.Box().Style(stTwoColGrid).Children(func() {
			a.devicesCard(c)
			a.audioOutputCard(c)
		})
	})
}

func (a *App) heroRemoteCard(c *ui.Context) {
	_ = c
	ui.Column().Style(stCard).Children(func() {
		// Clean header row: Remote icon + Name + Model pill + inline Battery + Connection status pill
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12), s.Wrap(true)).Children(func() {
			ui.Row().Style(s.Gap(12), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
				ui.Box().Style(
					s.Width(42), s.Height(42), s.Radius(12), s.NoShrink(true),
					s.Align(s.Center), s.Justify(s.Center),
					s.Background(func() s.Color {
						if a.snap.Get().ConnectedDevice != nil {
							return colorMiOrangeSoft
						}
						return colorSubCardBg
					}),
				).Children(func() {
					ui.Show(func() bool {
						return a.snap.Get().ConnectedDevice != nil
					}, func() {
						kColorIcon(kubaiColorRemoteOrange, 26)
					}, func() {
						kColorIcon(kubaiColorRemoteMuted, 26)
					})
				})

				ui.Column().Style(s.Gap(3), s.Grow(1), s.MinWidth(0)).Children(func() {
					ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
						ui.Text(func() string {
							snap := a.snap.Get()
							lang := a.lang()
							if snap.ConnectedDevice != nil && snap.ConnectedDevice.Name != "" {
								return snap.ConnectedDevice.Name
							}
							return tr(lang, "No Remote Connected", "未连接遥控器")
						}).Style(s.FontSize(16), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text))

						ui.Show(func() bool {
							return a.snap.Get().ConnectedDevice != nil
						}, func() {
							ui.Text(func() string {
								dev := a.snap.Get().ConnectedDevice
								if dev == nil {
									return ""
								}
								return formatModel(a.lang(), dev.Model, dev.LowNibbleFirst)
							}).Style(stPillOrange)
						})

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
								Style(s.Gap(4), s.Align(s.Center)).
								Children(func() {
									kReactiveIcon(func() *ui.SVG {
										dev := a.snap.Get().ConnectedDevice
										if dev == nil {
											return kubaiBatteryEmpty
										}
										return batteryIconSVG(dev.BatteryLevel, dev.PowerState)
									}, 15, func() s.Color {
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
									}).Style(stMutedText, s.FontWeight(s.Medium))
								})
						})
					})

					ui.Show(func() bool {
						snap := a.snap.Get()
						return snap.ConnectedDevice == nil && snap.Phase != bridge.PhaseStopped && snap.Phase != bridge.PhaseBluetoothUnavailable
					}, func() {
						ui.Text(func() string {
							return formatStatusMessage(a.lang(), a.snap.Get())
						}).Style(stMutedText)
					})
				})
			})

			ui.Text(func() string {
				return formatPhase(a.lang(), a.snap.Get().Phase)
			}).Style(
				stPillBase,
				s.NoShrink(true),
				s.Background(func() s.Color {
					switch a.snap.Get().Phase {
					case bridge.PhaseReady:
						return colorSuccessBg
					case bridge.PhaseScanning, bridge.PhaseConnecting, bridge.PhaseDiscovering, bridge.PhaseAwaitingCaps, bridge.PhaseWaitingReconnect:
						return colorWarnBg
					case bridge.PhaseBluetoothUnavailable:
						return colorDangerBg
					default:
						return colorMutedBg
					}
				}),
				s.TextColor(func() s.Color {
					switch a.snap.Get().Phase {
					case bridge.PhaseReady:
						return colorSuccessFg
					case bridge.PhaseScanning, bridge.PhaseConnecting, bridge.PhaseDiscovering, bridge.PhaseAwaitingCaps, bridge.PhaseWaitingReconnect:
						return colorWarnFg
					case bridge.PhaseBluetoothUnavailable:
						return colorDangerFg
					default:
						return s.Palette.TextMuted
					}
				}),
			)
		})

		// Primary action row: crisp icon-led connection controls
		ui.Row().Style(stWrapRow).Children(func() {
			ui.ButtonBase().
				Label(func() string {
					lang := a.lang()
					if a.snap.Get().Scanning {
						return tr(lang, "Stop Scan", "停止扫描")
					}
					return tr(lang, "Scan", "扫描")
				}).
				Style(stActionPrimaryBtn).
				OnClick(func() {
					if a.ctrl == nil {
						return
					}
					if a.snap.Peek().Scanning {
						a.ctrl.StopScan()
					} else {
						a.ctrl.StartScan()
					}
				}).
				Children(func() {
					kReactiveIcon(func() *ui.SVG {
						if a.snap.Get().Scanning {
							return kubaiStop
						}
						return kubaiBluetoothSearching
					}, 13, func() s.Color { return s.Hex("#FFFFFF") })
					ui.Text(func() string {
						lang := a.lang()
						if a.snap.Get().Scanning {
							return tr(lang, "Stop Scan", "停止扫描")
						}
						return tr(lang, "Scan", "扫描")
					}).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(s.Hex("#FFFFFF")))
				})

			ui.Show(func() bool {
				return a.snap.Get().Phase != bridge.PhaseReady
			}, func() {
				ui.ButtonBase().
					Label(a.t("Reconnect", "重连")).
					Style(stActionChipBtn).
					OnClick(func() {
						if a.ctrl != nil {
							a.ctrl.ReconnectNow()
						}
					}).
					Children(func() {
						kIcon(kubaiRotateCw, 13, s.Palette.TextMuted)
						ui.Text(a.t("Reconnect", "重连")).Style(s.FontSize(12.5), s.FontWeight(s.Medium))
					})
			})

			ui.Show(func() bool {
				return a.snap.Get().ConnectedDevice != nil
			}, func() {
				ui.ButtonBase().
					Label(a.t("Disconnect", "断开")).
					Style(stActionChipBtn).
					OnClick(func() {
						if a.ctrl != nil {
							a.ctrl.Disconnect()
						}
					}).
					Children(func() {
						kIcon(kubaiUnplug, 13, s.Palette.TextMuted)
						ui.Text(a.t("Disconnect", "断开")).Style(s.FontSize(12.5), s.FontWeight(s.Medium))
					})
			})
		})

		// 60-second hardware voice timeout warning banner (>=53s warning, >=57s critical)
		ui.Show(func() bool {
			return a.snap.Get().VoiceWarning != ""
		}, func() {
			ui.Row().Style(
				s.Width(s.Fill),
				s.Radius(10),
				s.BorderWidth(1),
				s.Padding(10, 14),
				s.Gap(10),
				s.Align(s.Center),
				s.Background(func() s.Color {
					if a.snap.Get().VoiceWarning == "critical" {
						return colorDangerBg
					}
					return colorWarnBg
				}),
				s.BorderColor(func() s.Color {
					if a.snap.Get().VoiceWarning == "critical" {
						return colorDangerFg.Alpha(0.5)
					}
					return colorWarnFg.Alpha(0.5)
				}),
			).Children(func() {
				kDynIcon(kubaiTimer, 15, func() s.Color {
					if a.snap.Get().VoiceWarning == "critical" {
						return colorDangerFg
					}
					return colorWarnFg
				})
				ui.Text(func() string {
					snap := a.snap.Get()
					lang := a.lang()
					rem := max(0.0, 60.0-snap.VoiceDurationSec)
					if snap.VoiceWarning == "critical" {
						return fmt.Sprintf(
							tr(lang,
								"60s limit · %.1fs left",
								"60 秒上限 · 剩余 %.1fs",
							),
							rem,
						)
					}
					return fmt.Sprintf(
						tr(lang,
							"60s limit · %.1fs / 60s",
							"60 秒上限 · %.1fs / 60s",
						),
						snap.VoiceDurationSec,
					)
				}).Style(
					s.FontSize(12.5),
					s.FontWeight(s.Semibold),
					s.TextColor(func() s.Color {
						if a.snap.Get().VoiceWarning == "critical" {
							return colorDangerFg
						}
						return colorWarnFg
					}),
				)
			})
		})

		// Live Voice Audio Monitor: auto-appears ONLY while actively streaming voice
		ui.Show(func() bool {
			return a.snap.Get().VoiceStreaming
		}, func() {
			ui.Divider()
			a.liveWaveformBox()
		})
	})
}

func (a *App) liveWaveformBox() {
	ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Text(a.t("Live Voice Audio Monitor", "实时语音音频监测")).Style(stSectionTitle)
				ui.Text(func() string {
					snap := a.snap.Get()
					lang := a.lang()
					if snap.VoiceStreaming {
						return fmt.Sprintf(tr(lang, "Streaming %.1fs", "语音传输中 %.1fs"), snap.VoiceDurationSec)
					}
					return tr(lang, "Idle", "空闲")
				}).Style(
					stPillBase,
					s.Background(func() s.Color {
						if a.snap.Get().VoiceStreaming {
							return colorMiOrangeSoft
						}
						return colorMutedBg
					}),
					s.TextColor(func() s.Color {
						if a.snap.Get().VoiceStreaming {
							return colorMiOrange
						}
						return s.Palette.TextMuted
					}),
				)
			})
			ui.Text(func() string {
				return fmt.Sprintf("RMS %.0f%%", a.snap.Get().VoiceRMS*100)
			}).Style(stMonoMuted)
		})

		ui.Meter(func() float64 {
			return float64(a.snap.Get().VoiceRMS)
		}, 0, 1, &ui.MeterLevels{Warning: 0.7, Critical: 0.9}).
			Label(a.t("Voice Level", "语音电平")).
			Style(s.Width(s.Fill), s.Height(6))

		// 64-bar live waveform visualizer using Element.Draw (Peek-only inside Draw!)
		var waveEl ui.Element
		ui.Box().Ref(&waveEl).
			Style(
				s.Width(s.Fill),
				s.Height(64),
				s.Radius(8),
				s.Background(colorWaveformBg),
				s.BorderWidth(1),
				s.BorderColor(colorHairline),
			).
			Draw(func(p *ui.Painter, r ui.Rect) {
				snap := a.snap.Peek()
				bars := snap.Waveform
				n := len(bars)
				if n == 0 {
					n = bridge.WaveformBars
				}
				padX := float32(8)
				innerW := max(float32(1), r.W-padX*2)
				barSlot := innerW / float32(n)
				barW := max(float32(2), barSlot-2)
				midY := r.Y + r.H/2

				// Subtle center baseline
				p.Fill(ui.Rect{X: r.X + padX, Y: midY - 0.5, W: innerW, H: 1}, colorDivider, 0)

				activeColor := colorMiOrange
				switch snap.VoiceWarning {
				case "critical":
					activeColor = colorDangerFg
				case "warning":
					activeColor = colorWarnFg
				}

				for i := 0; i < n; i++ {
					var v float32
					if i < len(bars) {
						v = bars[i]
					}
					if v < 0 {
						v = 0
					} else if v > 1 {
						v = 1
					}
					h := max(float32(3), v*(r.H-14))
					col := colorWaveformIdleBar
					if snap.VoiceStreaming || v > 0.02 {
						col = activeColor
					}
					x := r.X + padX + float32(i)*barSlot + (barSlot-barW)/2
					p.Fill(ui.Rect{X: x, Y: midY - h/2, W: barW, H: h}, col, barW/2)
				}
			})

		ui.Effect(func() {
			_ = a.snap.Get()
			waveEl.Repaint()
		})
	})
}

func (a *App) telemetryTile(label func() string, value func() string) {
	ui.Column().Style(s.Width(s.Fill), s.Padding(4, 2), s.Gap(3)).Children(func() {
		ui.Text(label).Style(stSmallMuted)
		ui.Text(value).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
	})
}

func (a *App) devicesCard(c *ui.Context) {
	_ = c
	// Canvas section header -> ONE hairline-divided white surface (ZERO card-inside-card!)
	ui.Column().Style(stSection).Children(func() {
		ui.Row().Style(stSectionHeaderRow).Children(func() {
			ui.Text(a.t("Remotes & Devices", "遥控器设备")).Style(stCanvasSectionTitle, s.Grow(1), s.MinWidth(0))
			ui.Text(func() string {
				n := len(mergeUnifiedDevices(a.snap.Get()))
				return fmt.Sprintf(tr(a.lang(), "%d devices", "%d 台设备"), n)
			}).Style(stPillMuted, s.NoShrink(true))
		})

		// Single deduplicated list merged from Discovered + KnownRemotes (keyed by normalized ID)
		ui.Show(func() bool {
			return len(mergeUnifiedDevices(a.snap.Get())) > 0
		}, func() {
			ui.Column().Style(stSurfaceGroup).Children(func() {
				ui.For(func() []string {
					devs := mergeUnifiedDevices(a.snap.Get())
					keys := make([]string, len(devs))
					for i, d := range devs {
						keys[i] = d.Key
					}
					return keys
				}, func(key string) string {
					return key
				}, func(key string) {
					lookup := func() unifiedDevice {
						for _, d := range mergeUnifiedDevices(a.snap.Get()) {
							if d.Key == key {
								return d
							}
						}
						return unifiedDevice{Key: key, ID: key}
					}

					ui.Row().
						Tooltip(func() string { return shortDeviceID(lookup().ID) }).
						Style(
							s.Width(s.Fill),
							s.Padding(12, 14),
							s.Align(s.Center),
							s.Justify(s.SpaceBetween),
							s.Gap(8),
							s.BorderWidth(0, 0, 1, 0),
							s.BorderColor(colorDivider),
						).
						Children(func() {
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
								ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
									kIcon(kubaiRemote, 14, s.Palette.TextMuted)
									ui.Text(func() string {
										d := lookup()
										lang := a.lang()
										if d.Name != "" {
											return d.Name
										}
										if d.Saved {
											return tr(lang, "Xiaomi Remote", "小米遥控器")
										}
										return tr(lang, "Unnamed BLE Device", "未命名蓝牙设备")
									}).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))

									// Model badge (RC003 / RC001) when known
									ui.Show(func() bool {
										m := lookup().Model
										return m != "" && m != atvv.ModelUnknown
									}, func() {
										ui.Text(func() string {
											return string(lookup().Model)
										}).Style(stPillAccent)
									})

									// Admission badge for foreign-rejected or newly discovered non-saved devices
									ui.Show(func() bool {
										d := lookup()
										if d.Admission.ForeignProduct {
											return true
										}
										return d.Discovered && d.Model == "" && !d.Saved
									}, func() {
										ui.Text(func() string {
											return formatAdmission(a.lang(), lookup().Admission)
										}).Style(
											stPillBase,
											s.Background(func() s.Color { return admissionPillBg(lookup().Admission) }),
											s.TextColor(func() s.Color { return admissionPillFg(lookup().Admission) }),
										)
									})
								})

								// Concise subtitle: Saved and/or live RSSI (< 0) only; hide noisy 0 dBm / raw IDs
								ui.Show(func() bool {
									d := lookup()
									return d.Saved || (d.Discovered && d.RSSI < 0)
								}, func() {
									ui.Text(func() string {
										d := lookup()
										lang := a.lang()
										parts := make([]string, 0, 2)
										if d.Saved {
											parts = append(parts, tr(lang, "Saved", "已保存"))
										}
										if d.Discovered && d.RSSI < 0 {
											parts = append(parts, fmt.Sprintf("%d dBm", d.RSSI))
										}
										return strings.Join(parts, " • ")
									}).Style(stSmallMuted)
								})
							})

							ui.Button(func() string {
								if lookup().Connected {
									return tr(a.lang(), "Connected", "已连接")
								}
								return tr(a.lang(), "Connect", "连接")
							}).
								Style(s.NoShrink(true)).
								Disabled(func() bool {
									d := lookup()
									return d.Connected || d.Admission.ForeignProduct
								}).
								OnClick(func() {
									if a.ctrl != nil {
										a.ctrl.Connect(lookup().ID)
									}
								})
						})
				})
			})
		}, func() {
			ui.Column().Style(stCard, s.Align(s.Center), s.Padding(24), s.Gap(6)).Children(func() {
				kIcon(kubaiBluetoothSearching, 20, s.Palette.TextMuted)
				ui.Text(a.t("No Remotes Found", "未发现遥控器")).Style(stMutedText)
			})
		})
	})
}

func admissionPillBg(adm atvv.AdmissionResult) s.Color {
	if adm.ForeignProduct || adm.Reason == atvv.RejectForeignProduct {
		return colorDangerBg
	}
	if adm.Accepted {
		if adm.Reason == atvv.AdmitSavedTarget || adm.Reason == atvv.AdmitKnownDevice {
			return colorAccentBg
		}
		return colorSuccessBg
	}
	return colorMutedBg
}

func admissionPillFg(adm atvv.AdmissionResult) s.Color {
	if adm.ForeignProduct || adm.Reason == atvv.RejectForeignProduct {
		return colorDangerFg
	}
	if adm.Accepted {
		if adm.Reason == atvv.AdmitSavedTarget || adm.Reason == atvv.AdmitKnownDevice {
			return colorAccentFg
		}
		return colorSuccessFg
	}
	return s.Palette.TextMuted
}

func (a *App) selectedAudioDevice(snap bridge.Snapshot) (macos.AudioDevice, bool) {
	uid := snap.Settings.OutputDeviceUID
	if uid == "" {
		return macos.AudioDevice{}, false
	}
	for _, dev := range snap.OutputDevices {
		if dev.UID == uid {
			return dev, true
		}
	}
	return macos.AudioDevice{}, false
}

func (a *App) audioOutputCard(c *ui.Context) {
	// Canvas section header -> ONE clean surface directly on canvas
	ui.Column().Style(stSection).Children(func() {
		ui.Row().Style(stSectionHeaderRow).Children(func() {
			ui.Text(a.t("Virtual Microphone", "虚拟麦克风")).Style(stCanvasSectionTitle, s.Grow(1), s.MinWidth(0))
			iconActionButton(kubaiRotateCw, 13, s.Palette.TextMuted, a.t("Refresh Devices", "刷新设备"), func() {
				if a.ctrl != nil {
					a.ctrl.RefreshOutputDevices()
					c.Toast(tr(a.langPeek(), "Refreshed audio devices", "已刷新音频设备列表"))
				}
			})
		})

		ui.Column().Style(stCard, s.Padding(14, 16), s.Gap(12)).Children(func() {
			// Crisp 1-line amber pill when no virtual mic driver is installed
			ui.Show(func() bool {
				return !a.snap.Get().HasVirtualMic
			}, func() {
				ui.Row().Style(stBannerWarn, s.Padding(6, 10), s.Gap(6)).Children(func() {
					kIcon(kubaiTriangleAlert, 13, colorWarnFg)
					ui.Text(a.t("No virtual mic detected", "未检测到虚拟麦克风")).Style(s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(colorWarnFg))
				})
			})

			// Visual 1-line Audio Route Flow: [Remote] -> [Dropdown: MiRemoteV 2ch ▾]
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Row().Style(
					s.Padding(7, 10),
					s.Radius(8),
					s.Background(colorSubCardBg),
					s.Gap(6),
					s.Align(s.Center),
					s.NoShrink(true),
				).Children(func() {
					kIcon(kubaiRemote, 14, colorMiOrange)
					ui.Text(a.t("Remote", "遥控器")).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.NoWrap(true))
				})

				kIcon(kubaiArrowRight, 14, s.Palette.TextMuted)

				// Destination dropdown button with native grouped menu
				ui.ButtonBase().
					Label(a.t("Audio Output Route", "虚拟麦克风输出")).
					Style(
						stSelectableRow,
						s.Grow(1),
						s.MinWidth(0),
						s.Padding(7, 10),
						s.Justify(s.SpaceBetween),
						s.Overflow(s.Clip),
					).
					Menu(func(m *ui.Menu) {
						a.populateAudioOutputMenu(c, m)
					}).
					Children(func() {
						ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
							kReactiveIcon(func() *ui.SVG {
								dev, ok := a.selectedAudioDevice(a.snap.Get())
								if !ok {
									return kubaiVolumeX
								}
								if dev.IsVirtualMic {
									return kubaiMic
								}
								return kubaiSpeaker
							}, 14, func() s.Color {
								dev, ok := a.selectedAudioDevice(a.snap.Get())
								if !ok {
									return s.Palette.TextMuted
								}
								if dev.IsVirtualMic {
									return colorSuccessFg
								}
								return s.Palette.TextMuted
							})

							ui.Text(func() string {
								dev, ok := a.selectedAudioDevice(a.snap.Get())
								if !ok {
									return tr(a.lang(), "Disabled", "禁用")
								}
								return dev.Name
							}).Style(
								s.FontSize(12.5),
								s.FontWeight(s.Semibold),
								s.TextColor(s.Palette.Text),
								s.MinWidth(0),
								s.SingleLine(true),
							)

							ui.Show(func() bool {
								dev, ok := a.selectedAudioDevice(a.snap.Get())
								return ok && dev.IsVirtualMic
							}, func() {
								ui.Text(a.t("Virtual Mic", "虚拟麦克风")).Style(stPillSuccess, s.NoShrink(true))
							})
						})

						kIcon(kubaiChevronDown, 13, s.Palette.TextMuted)
					})
			})

			ui.Divider()

			// Output Volume Gain Control (0% - 1000%, step 20%)
			ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
					ui.Text(a.t("Gain", "音量增益")).Style(s.FontSize(12.5), s.FontWeight(s.Semibold))
					ui.Text(func() string {
						return fmt.Sprintf("%d%%", a.snap.Get().Settings.OutputVolumePercent)
					}).Style(stMonoText, s.FontWeight(s.Bold))
				})

				ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.Button("-20%").Style(s.Padding(4, 8), s.NoShrink(true)).OnClick(func() {
						if a.ctrl != nil {
							cur := a.snap.Peek().Settings.OutputVolumePercent
							a.ctrl.SetOutputVolume(max(0, cur-20))
						}
					})

					a.syncedSlider(
						a.t("Output Volume", "输出音量"),
						0, 1000, 20,
						func(snap bridge.Snapshot) int { return snap.Settings.OutputVolumePercent },
						func(v int) {
							if a.ctrl != nil {
								a.ctrl.SetOutputVolume(v)
							}
						},
					).Style(s.Grow(1), s.MinWidth(0))

					ui.Button("+20%").Style(s.Padding(4, 8), s.NoShrink(true)).OnClick(func() {
						if a.ctrl != nil {
							cur := a.snap.Peek().Settings.OutputVolumePercent
							a.ctrl.SetOutputVolume(min(1000, cur+20))
						}
					})

					ui.Button("100%").Style(s.Padding(4, 8), s.NoShrink(true)).OnClick(func() {
						if a.ctrl != nil {
							a.ctrl.SetOutputVolume(100)
						}
					})
				})
			})
		})
	})
}

func (a *App) populateAudioOutputMenu(c *ui.Context, m *ui.Menu) {
	snap := a.snap.Peek()
	lang := a.langPeek()
	curUID := snap.Settings.OutputDeviceUID

	var virtualMics []macos.AudioDevice
	var otherOutputs []macos.AudioDevice
	for _, dev := range snap.OutputDevices {
		if dev.IsVirtualMic {
			virtualMics = append(virtualMics, dev)
		} else {
			otherOutputs = append(otherOutputs, dev)
		}
	}

	selectDev := func(uid string) {
		if a.ctrl == nil {
			return
		}
		if err := a.ctrl.SelectOutputDevice(uid); err != nil {
			c.Toast(err.Error())
		}
	}

	// 1. Virtual Microphones right at the top
	for _, d := range virtualMics {
		dev := d
		m.Item(dev.Name).
			Trailing(tr(lang, "Virtual Mic", "虚拟麦克风")).
			Radio(curUID == dev.UID).
			OnClick(func() { selectDev(dev.UID) })
	}

	// 2. Other physical speakers tucked neatly in a monitor submenu
	if len(otherOutputs) > 0 {
		if len(virtualMics) > 0 {
			m.Separator()
		}
		m.Submenu(tr(lang, "Other Outputs (Monitor)", "其他输出设备（监听调试）"), func(sub *ui.Menu) {
			for _, d := range otherOutputs {
				dev := d
				item := sub.Item(dev.Name).
					Radio(curUID == dev.UID).
					OnClick(func() { selectDev(dev.UID) })
				if dev.IsDefault {
					item.Trailing(tr(lang, "Default", "默认"))
				}
			}
		})
	}

	// 3. Disabled option
	if len(virtualMics) > 0 || len(otherOutputs) > 0 {
		m.Separator()
	}
	m.Item(tr(lang, "Disabled", "禁用")).
		Radio(curUID == "").
		OnClick(func() { selectDev("") })
}
