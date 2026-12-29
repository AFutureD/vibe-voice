package uiapp

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"xiaomi-remote/internal/atvv"
	"xiaomi-remote/internal/bridge"
	"xiaomi-remote/internal/store"
)

type buttonZone struct {
	TitleEN string
	TitleZH string
	Buttons []atvv.RemoteButton
}

// remoteHardwareZones groups all 13 RC003 buttons into 3 natural physical clusters
// mirroring the 3D remote beside the list.
var remoteHardwareZones = []buttonZone{
	{
		TitleEN: "TOP",
		TitleZH: "顶部",
		Buttons: []atvv.RemoteButton{
			atvv.ButtonPower,
			atvv.ButtonVoice,
		},
	},
	{
		TitleEN: "D-PAD",
		TitleZH: "方向盘",
		Buttons: []atvv.RemoteButton{
			atvv.ButtonUp,
			atvv.ButtonLeft,
			atvv.ButtonOK,
			atvv.ButtonRight,
			atvv.ButtonDown,
		},
	},
	{
		TitleEN: "CONTROLS",
		TitleZH: "功能与音量",
		Buttons: []atvv.RemoteButton{
			atvv.ButtonBack,
			atvv.ButtonHome,
			atvv.ButtonVolUp,
			atvv.ButtonVolDown,
			atvv.ButtonMenu,
			atvv.ButtonTV,
		},
	},
}

// remoteButtonOrder lists all 13 Xiaomi Remote 2 Pro buttons in physical top-to-bottom order.
var remoteButtonOrder = []atvv.RemoteButton{
	atvv.ButtonPower,
	atvv.ButtonVoice,
	atvv.ButtonUp,
	atvv.ButtonLeft,
	atvv.ButtonOK,
	atvv.ButtonRight,
	atvv.ButtonDown,
	atvv.ButtonBack,
	atvv.ButtonHome,
	atvv.ButtonVolUp,
	atvv.ButtonVolDown,
	atvv.ButtonMenu,
	atvv.ButtonTV,
}

var actionMenuCategories = []string{
	store.CategoryBasic,
	store.CategoryNavigation,
	store.CategorySystemMedia,
	store.CategoryMouse,
}

var holdModeChoices = []atvv.HoldMode{
	atvv.HoldOnce,
	atvv.HoldRepeatSingle,
	atvv.HoldRepeatLong,
	atvv.HoldSingleHold,
	atvv.HoldLongHold,
}

func buttonMedallionIcon(btn atvv.RemoteButton) *ui.SVG {
	switch btn {
	case atvv.ButtonPower:
		return kubaiPower
	case atvv.ButtonVoice:
		return kubaiMic
	case atvv.ButtonUp:
		return kubaiArrowUp
	case atvv.ButtonDown:
		return kubaiArrowDown
	case atvv.ButtonLeft:
		return kubaiArrowLeft
	case atvv.ButtonRight:
		return kubaiArrowRight
	case atvv.ButtonOK:
		return kubaiCircleDot
	case atvv.ButtonBack:
		return kubaiChevronLeft
	case atvv.ButtonHome:
		return kubaiHome
	case atvv.ButtonVolUp:
		return kubaiPlus
	case atvv.ButtonVolDown:
		return kubaiMinus
	case atvv.ButtonMenu:
		return kubaiMenu
	case atvv.ButtonTV:
		return kubaiTv
	default:
		return kubaiCircleDot
	}
}

func remoteDimensions(spec RemoteAnchorSpec, winSize ui.Size) (float32, float32) {
	aspect := float32(628) / float32(2336)
	if spec.Width > 0 && spec.Height > 0 {
		aspect = float32(spec.Width) / float32(spec.Height)
	}
	availH := winSize.Height - 156
	if availH > 535 {
		availH = 535
	}
	if availH < 360 {
		availH = 360
	}
	dispH := availH
	dispW := dispH * aspect
	return dispW, dispH
}

func (a *App) pageMapping(c *ui.Context) {
	// Track row elements so clicking a button on the fixed 3D remote highlights and scrolls to its row.
	rowRefs := make(map[atvv.RemoteButton]*ui.Element, len(remoteButtonOrder))
	for _, b := range remoteButtonOrder {
		var el ui.Element
		rowRefs[b] = &el
	}

	// Fixed viewport layout: left 3D remote Studio Stage NEVER scrolls; ONLY the right hardware-zone list scrolls.
	ui.Column().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.MinWidth(0),
		s.MinHeight(0),
		s.Overflow(s.Clip),
		s.Padding(20, 24),
		s.Gap(14),
	).Children(func() {
		// Fixed header bar with Enable Custom Mapping switch, compact Speed toggle, and Restore Defaults
		a.pageHeader(
			"Button Mapping",
			"按键映射",
			func() {
				ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
					ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
						a.syncedSwitch(
							a.t("Enable Custom Mapping", "启用自定义映射"),
							func(snap bridge.Snapshot) bool { return snap.Settings.CustomMappingEnabled },
							func(on bool) {
								if a.ctrl != nil {
									a.ctrl.UpdateSettings(func(cfg *store.Settings) {
										cfg.CustomMappingEnabled = on
									})
								}
							},
						)
						ui.Text(a.t("Enable Custom Mapping", "启用自定义映射")).Style(s.FontSize(12.5), s.FontWeight(s.Medium))
					})

					// Compact collapsible Button Speed toggle showing icon + live ms summary
					speedActive := func() bool { return a.speedExpanded.Get() }
					ui.ButtonBase().
						Label(a.t("Button Speed", "按键速度")).
						Tooltip(a.t("Button Speed", "按键速度")).
						Style(stChip, s.Padding(5, 9), s.NoShrink(true), s.When(speedActive, stChipActive)).
						OnClick(func() { a.speedExpanded.Set(!a.speedExpanded.Peek()) }).
						Children(func() {
							ui.Row().Style(s.Gap(5), s.Align(s.Center)).Children(func() {
								kDynIcon(kubaiSliders, 12, func() s.Color {
									if speedActive() {
										return colorAccentFg
									}
									return s.Palette.TextMuted
								})
								ui.Text(func() string {
									cfg := a.snap.Get().Settings
									return fmt.Sprintf("%d/%dms", cfg.DoubleClickMs, cfg.LongPressMs)
								}).Style(s.FontSize(11.5), s.FontWeight(s.Medium), s.NoWrap(true))
								kReactiveIcon(func() *ui.SVG {
									if a.speedExpanded.Get() {
										return kubaiChevronUp
									}
									return kubaiChevronDown
								}, 11, func() s.Color {
									if speedActive() {
										return colorAccentFg
									}
									return s.Palette.TextMuted
								})
							})
						})

					ui.ButtonBase().
						Label(a.t("Restore Defaults", "恢复默认")).
						Tooltip(a.t("Restore Defaults", "恢复默认")).
						Style(stActionChipBtn, s.Padding(5, 9)).
						OnClick(func() {
							if a.ctrl != nil {
								a.ctrl.RestoreDefaultMappings()
								c.Toast(tr(a.langPeek(), "Restored default button mappings", "已恢复默认按键映射"))
							}
						}).
						Children(func() {
							kIcon(kubaiRotateCcw, 13, s.Palette.TextMuted)
							ui.Text(a.t("Restore Defaults", "恢复默认")).Style(s.FontSize(12), s.FontWeight(s.Medium))
						})
				})
			},
		)

		// Compact permission status banner when Input Monitoring and/or Accessibility is needed.
		needsInputMonitoring := func() bool {
			snap := a.snap.Get()
			return !snap.HIDActive || !isPermissionGranted(snap.Permissions.InputMonitoring)
		}
		needsAccessibility := func() bool {
			return !isPermissionGranted(a.snap.Get().Permissions.Accessibility)
		}
		needsAnyPermission := func() bool {
			return needsInputMonitoring() || needsAccessibility()
		}

		ui.Show(needsAnyPermission, func() {
			ui.Row().Style(stBannerWarn, s.Padding(7, 12), s.Justify(s.SpaceBetween), s.Wrap(true)).Children(func() {
				ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Grow(1), s.MinWidth(180)).Children(func() {
					kIcon(kubaiShieldAlert, 15, colorWarnFg)
					ui.Text(func() string {
						snap := a.snap.Get()
						missInput := !snap.HIDActive || !isPermissionGranted(snap.Permissions.InputMonitoring)
						missAX := !isPermissionGranted(snap.Permissions.Accessibility)
						return formatMappingPermissionSummary(a.lang(), missInput, missAX)
					}).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colorWarnFg), s.Grow(1), s.MinWidth(0))
				})
				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true), s.NoShrink(true)).Children(func() {
					ui.Show(needsInputMonitoring, func() {
						ui.ButtonBase().
							Label(a.t("Input Monitoring", "输入监控")).
							Style(stActionChipBtn, s.Padding(4, 9)).
							OnClick(func() {
								if a.ctrl != nil {
									_ = a.ctrl.OpenSystemSettings("input_monitoring")
								}
							}).
							Children(func() {
								ui.Text(a.t("Input Monitoring", "输入监控")).Style(s.FontSize(12), s.FontWeight(s.Medium))
								kIcon(kubaiArrowUpRight, 12, s.Palette.TextMuted)
							})
					})
					ui.Show(needsAccessibility, func() {
						ui.ButtonBase().
							Label(a.t("Accessibility", "辅助功能")).
							Style(stActionChipBtn, s.Padding(4, 9)).
							OnClick(func() {
								if a.ctrl != nil {
									_ = a.ctrl.OpenSystemSettings("accessibility")
								}
							}).
							Children(func() {
								ui.Text(a.t("Accessibility", "辅助功能")).Style(s.FontSize(12), s.FontWeight(s.Medium))
								kIcon(kubaiArrowUpRight, 12, s.Palette.TextMuted)
							})
					})
					iconActionButton(kubaiRotateCw, 13, colorWarnFg, a.t("Refresh", "刷新"), func() {
						if a.ctrl != nil {
							a.ctrl.RefreshPermissions()
							c.Toast(tr(a.langPeek(), "Refreshed permissions", "已刷新权限状态"))
						}
					})
				})
			})
		})

		// Collapsible Button Speed Panel (single-layer surface, zero card-inside-card)
		ui.Show(func() bool {
			return a.speedExpanded.Get()
		}, func() {
			ui.Column().Style(stCard, s.Padding(12, 14), s.Gap(10)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
					ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
						ui.Text(a.t("Speed", "速度")).Style(stSectionTitle)
						ui.Text(func() string {
							lang := a.lang()
							snap := a.snap.Get()
							if snap.HIDActive && isPermissionGranted(snap.Permissions.InputMonitoring) && isPermissionGranted(snap.Permissions.Accessibility) {
								return tr(lang, "HID Active", "HID 已激活")
							}
							return tr(lang, "Permission Needed", "需要权限")
						}).Style(
							stPillBase,
							s.Background(func() s.Color {
								snap := a.snap.Get()
								if snap.HIDActive && isPermissionGranted(snap.Permissions.InputMonitoring) && isPermissionGranted(snap.Permissions.Accessibility) {
									return colorSuccessBg
								}
								return colorWarnBg
							}),
							s.TextColor(func() s.Color {
								snap := a.snap.Get()
								if snap.HIDActive && isPermissionGranted(snap.Permissions.InputMonitoring) && isPermissionGranted(snap.Permissions.Accessibility) {
									return colorSuccessFg
								}
								return colorWarnFg
							}),
						)
					})
					ui.Button(a.t("Done", "收起")).Style(s.Padding(3, 10)).OnClick(func() {
						a.speedExpanded.Set(false)
					})
				})

				ui.Box().Style(stTwoColGrid).Children(func() {
					// Double-click window (50-500ms)
					ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Align(s.Center)).Children(func() {
							ui.Text(a.t("Double-Click", "双击")).Style(s.FontSize(12), s.FontWeight(s.Semibold))
							ui.Text(func() string {
								return fmt.Sprintf("%d ms", a.snap.Get().Settings.DoubleClickMs)
							}).Style(stMonoText, s.FontWeight(s.Bold))
						})
						ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
							ui.Button("-50").Style(s.Padding(4, 8), s.NoShrink(true)).OnClick(func() {
								a.stepDoubleClick(-50)
							})
							a.syncedStepSlider(
								a.t("Double-Click", "双击"),
								50, 500, 50,
								func(snap bridge.Snapshot) int { return snap.Settings.DoubleClickMs },
								func(ms int) {
									if a.ctrl != nil {
										a.ctrl.UpdateSettings(func(cfg *store.Settings) { cfg.DoubleClickMs = ms })
									}
								},
							).Style(s.Grow(1), s.MinWidth(0))
							ui.Button("+50").Style(s.Padding(4, 8), s.NoShrink(true)).OnClick(func() {
								a.stepDoubleClick(50)
							})
						})
					})

					// Long-press threshold (300-1000ms)
					ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Align(s.Center)).Children(func() {
							ui.Text(a.t("Long-Press", "长按")).Style(s.FontSize(12), s.FontWeight(s.Semibold))
							ui.Text(func() string {
								return fmt.Sprintf("%d ms", a.snap.Get().Settings.LongPressMs)
							}).Style(stMonoText, s.FontWeight(s.Bold))
						})
						ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
							ui.Button("-50").Style(s.Padding(4, 8), s.NoShrink(true)).OnClick(func() {
								a.stepLongPress(-50)
							})
							a.syncedStepSlider(
								a.t("Long-Press", "长按"),
								300, 1000, 50,
								func(snap bridge.Snapshot) int { return snap.Settings.LongPressMs },
								func(ms int) {
									if a.ctrl != nil {
										a.ctrl.UpdateSettings(func(cfg *store.Settings) { cfg.LongPressMs = ms })
									}
								},
							).Style(s.Grow(1), s.MinWidth(0))
							ui.Button("+50").Style(s.Padding(4, 8), s.NoShrink(true)).OnClick(func() {
								a.stepLongPress(50)
							})
						})
					})
				})
			})
		})

		// Split Workspace: Left FIXED 3D Remote Studio Stage | Right Independent Scrollable Hardware-Zone Keycap List
		ui.Row().Style(s.Width(s.Fill), s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Gap(18), s.Align(s.Stretch)).Children(func() {
			// Left column (100% FIXED — never scrolls away!)
			a.remoteSilhouetteView(c, func(btn atvv.RemoteButton) {
				a.selectedButton.Set(btn)
				if el := rowRefs[btn]; el != nil {
					el.ScrollIntoView(ui.ScrollIntoViewOptions{Align: s.Center})
				}
			})

			// Right column: Independent ScrollView with 3 physical hardware zones directly on canvas
			ui.ScrollView().Style(s.Grow(1), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(16), s.Padding(0, 12, 16, 0)).Children(func() {
					for _, zone := range remoteHardwareZones {
						z := zone
						ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(6)).Children(func() {
							// Quiet hardware zone header sitting directly on canvas
							ui.Text(a.t(z.TitleEN, z.TitleZH)).Style(stZoneHeader)

							// Single-layer grouped container for this hardware zone
							ui.Column().Style(stSurfaceGroup).Children(func() {
								for i, btn := range z.Buttons {
									if i > 0 {
										insetDivider(54)
									}
									b := btn
									if b == atvv.ButtonVoice {
										a.voiceInfoRow(c, rowRefs[b])
									} else {
										a.buttonKeycapRow(b, rowRefs[b])
									}
								}
							})
						})
					}
				})
			})
		})
	})
}

func (a *App) stepDoubleClick(delta int) {
	if a.ctrl == nil {
		return
	}
	cur := a.snap.Peek().Settings.DoubleClickMs
	next := min(500, max(50, cur+delta))
	a.ctrl.UpdateSettings(func(cfg *store.Settings) { cfg.DoubleClickMs = next })
}

func (a *App) stepLongPress(delta int) {
	if a.ctrl == nil {
		return
	}
	cur := a.snap.Peek().Settings.LongPressMs
	next := min(1000, max(300, cur+delta))
	a.ctrl.UpdateSettings(func(cfg *store.Settings) { cfg.LongPressMs = next })
}

// remoteSilhouetteView renders the Blender 3D RC003 remote centered inside a subtle borderless
// studio pedestal stage, dynamically sized proportionally so it fits edge-to-edge cleanly
// across both 1060x758 and 900x620 viewports.
func (a *App) remoteSilhouetteView(c *ui.Context, onSelect func(atvv.RemoteButton)) {
	imgSrc, spec, loadErr := loadRemoteAssets()
	winSize := c.Size()

	stageWidth := func() s.Length {
		if winSize.Get().Width < 960 {
			return s.Px(190)
		}
		return s.Px(224)
	}

	ui.Column().Style(
		stRemoteStudioStage,
		s.Width(stageWidth),
	).Children(func() {
		if loadErr != nil || imgSrc == nil {
			ui.Text(a.t("3D remote asset unavailable", "3D 遥控器图像加载失败")).Style(stSmallMuted)
			return
		}

		// 3D Remote image + 13 pixel-exact interactive button overlays
		ui.Box().Style(
			s.Width(func() s.Length {
				w, _ := remoteDimensions(spec, winSize.Get())
				return s.Px(w)
			}),
			s.Height(func() s.Length {
				_, h := remoteDimensions(spec, winSize.Get())
				return s.Px(h)
			}),
			s.Position(s.Relative),
			s.NoShrink(true),
		).Children(func() {
			ui.Image(imgSrc).
				Fit(ui.Contain).
				Label("Xiaomi Remote 2 Pro (RC003)").
				Style(
					s.Position(s.Absolute),
					s.Top(0),
					s.Left(0),
					s.Width(func() s.Length {
						w, _ := remoteDimensions(spec, winSize.Get())
						return s.Px(w)
					}),
					s.Height(func() s.Length {
						_, h := remoteDimensions(spec, winSize.Get())
						return s.Px(h)
					}),
				)

			for _, btn := range remoteButtonOrder {
				anchor, ok := spec.Buttons[btn]
				if !ok {
					continue
				}
				a.remoteHotspotButton(c, btn, anchor, spec, winSize, onSelect)
			}
		})
	})
}

func (a *App) remoteHotspotButton(
	c *ui.Context,
	btn atvv.RemoteButton,
	anchor RemoteAnchor,
	spec RemoteAnchorSpec,
	winSize ui.Reader[ui.Size],
	onSelect func(atvv.RemoteButton),
) {
	isVoice := btn == atvv.ButtonVoice
	isSelected := func() bool { return !isVoice && a.selectedButton.Get() == btn }
	isPressed := func() bool { return a.snap.Get().ActiveButtons[btn] }

	baseStyle := stRemoteHotspot
	if isVoice {
		baseStyle = stRemoteHotspotVoice
	}

	ui.ButtonBase().
		Label(func() string {
			lang := a.lang()
			return fmt.Sprintf("%s %s", tr(lang, "Remote", "遥控器"), formatButtonName(lang, btn))
		}).
		Tooltip(func() string {
			lang := a.lang()
			if isVoice {
				return tr(lang, "Voice", "语音键")
			}
			bm := a.snap.Get().Settings.ButtonMappings[btn]
			return fmt.Sprintf("%s · %s",
				formatButtonName(lang, btn),
				formatPresetLabel(lang, bm.SingleClick),
			)
		}).
		Style(
			baseStyle,
			s.Left(func() s.Length {
				w, _ := remoteDimensions(spec, winSize.Get())
				return s.Px(float32(anchor.CX-anchor.RX) * w)
			}),
			s.Top(func() s.Length {
				_, h := remoteDimensions(spec, winSize.Get())
				return s.Px(float32(anchor.CY-anchor.RY) * h)
			}),
			s.Width(func() s.Length {
				w, _ := remoteDimensions(spec, winSize.Get())
				return s.Px(float32(2*anchor.RX) * w)
			}),
			s.Height(func() s.Length {
				_, h := remoteDimensions(spec, winSize.Get())
				return s.Px(float32(2*anchor.RY) * h)
			}),
			s.Radius(func() float32 {
				if anchor.Shape == "circle" {
					return 999
				}
				dispW, dispH := remoteDimensions(spec, winSize.Get())
				w := float32(2*anchor.RX) * dispW
				h := float32(2*anchor.RY) * dispH
				return min(w, h) / 2
			}),
			s.When(isSelected, stRemoteHotspotSelected),
			s.When(isPressed, stRemoteHotspotPressed),
		).
		OnClick(func() {
			if isVoice {
				a.navigateTo(PageVoice)
				c.Toast(tr(a.langPeek(),
					"Voice key is dedicated to Voice Input — opened Voice Input",
					"语音键固定用于语音输入，已跳转至语音输入设置",
				))
				return
			}
			if onSelect != nil {
				onSelect(btn)
			}
		})
}

// buttonMedallion renders the 28x28 tactile circular hardware medallion echoing the physical RC003 button.
func (a *App) buttonMedallion(btn atvv.RemoteButton, isPressed func() bool) {
	isSilver := btn == atvv.ButtonPower || btn == atvv.ButtonVoice
	icon := buttonMedallionIcon(btn)

	ui.Box().Style(
		s.Width(28),
		s.Height(28),
		s.Radius(999),
		s.NoShrink(true),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Background(func() s.Color {
			if isPressed() {
				return colorRemotePressGlow
			}
			if isSilver {
				return colorMedallionSilver
			}
			return colorMedallionDark
		}),
	).Children(func() {
		kDynIcon(icon, 13, func() s.Color {
			if isPressed() {
				return s.Hex("#FFFFFF")
			}
			if isSilver {
				return colorMedallionSilverFg
			}
			return colorMedallionDarkFg
		})
	})
}

// voiceInfoRow renders the sleek dedicated Voice key row matching the 48px medallion keycap rhythm.
func (a *App) voiceInfoRow(c *ui.Context, ref *ui.Element) {
	isPressed := func() bool { return a.snap.Get().ActiveButtons[atvv.ButtonVoice] }
	ui.Row().
		Ref(ref).
		Tooltip(fmt.Sprintf("HID 0x%04X", atvv.ButtonUsage(atvv.ButtonVoice))).
		Style(
			s.Width(s.Fill),
			s.MinWidth(0),
			s.MinHeight(48),
			s.Padding(6, 14),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(12),
			s.Background(func() s.Color {
				if isPressed() {
					return colorMiOrangeSoft
				}
				return s.Transparent
			}),
		).
		Children(func() {
			ui.Row().Style(s.Gap(12), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
				a.buttonMedallion(atvv.ButtonVoice, isPressed)

				ui.Text(a.t("Voice", "语音键")).Style(
					s.Width(68),
					s.NoShrink(true),
					s.FontSize(13.5),
					s.FontWeight(s.Medium),
					s.TextColor(s.Palette.Text),
					s.SingleLine(true),
				)

				ui.Text(a.t("Dictation", "语音听写")).Style(stPillMuted)
			})

			ui.ButtonBase().
				Style(
					s.Padding(5, 9),
					s.Radius(7),
					s.Gap(3),
					s.Align(s.Center),
					s.NoShrink(true),
					s.Cursor(s.CursorPointer),
					s.Hover(s.Background(colorAccentBg)),
				).
				OnClick(func() {
					a.navigateTo(PageVoice)
					c.Toast(tr(a.langPeek(),
						"Opened Voice Input settings",
						"已跳转至语音输入设置",
					))
				}).
				Children(func() {
					ui.Text(a.t("Voice Input", "语音输入")).Style(
						s.FontSize(12),
						s.FontWeight(s.Medium),
						s.TextColor(colorAccentFg),
						s.NoWrap(true),
					)
					kIcon(kubaiChevronRight, 13, colorAccentFg)
				})
		})
}

// buttonKeycapRow renders a tactile 48px hardware-zone mapping row:
// [2px left selection bar] [28px medallion] [button name] [Primary Keycap + On-demand Double/Long/Hold pills] [quiet '+' cascading menu].
func (a *App) buttonKeycapRow(btn atvv.RemoteButton, ref *ui.Element) {
	isSelected := func() bool { return a.selectedButton.Get() == btn }
	isPressed := func() bool { return a.snap.Get().ActiveButtons[btn] }

	ui.Row().
		Ref(ref).
		Style(
			s.Width(s.Fill),
			s.MinWidth(0),
			s.MinHeight(48),
			s.Position(s.Relative),
			s.Padding(7, 14),
			s.Gap(12),
			s.Align(s.Center),
			s.Background(func() s.Color {
				if isPressed() {
					return colorMiOrangeSoft
				}
				if isSelected() {
					return colorRowSelectedBg
				}
				return s.Transparent
			}),
			s.When(func() bool { return !isSelected() && !isPressed() }, s.Hover(s.Background(colorRowHoverBg))),
		).
		Children(func() {
			// Refined 3x20 floating vertical pill indicator, vertically centered with left inset so it never clips card corners
			ui.Column().Style(stRowAccentWrap).Children(func() {
				ui.Box().Style(
					stRowAccentPill,
					s.Background(func() s.Color {
						if isPressed() {
							return colorRemotePressGlow
						}
						if isSelected() {
							return colorRowSelectedBar
						}
						return s.Transparent
					}),
				)
			})

			// Elements 1 & 2: Physical Button Medallion + Button Name (click selects row & highlights 3D remote)
			ui.ButtonBase().
				Tooltip(fmt.Sprintf("HID 0x%04X", atvv.ButtonUsage(btn))).
				Style(
					s.Gap(12),
					s.Align(s.Center),
					s.NoShrink(true),
					s.Cursor(s.CursorPointer),
				).
				OnClick(func() { a.selectedButton.Set(btn) }).
				Children(func() {
					a.buttonMedallion(btn, isPressed)
					ui.Text(func() string {
						return formatButtonName(a.lang(), btn)
					}).Style(
						s.Width(68),
						s.NoShrink(true),
						s.FontSize(13.5),
						s.FontWeight(func() s.Weight {
							if isSelected() {
								return s.Semibold
							}
							return s.Medium
						}),
						s.TextColor(s.Palette.Text),
						s.SingleLine(true),
					)
				})

			// Element 3: Tactile Keycap Pills (Primary + On-Demand Double/Long + Compact Hold indicator)
			ui.Row().Style(
				s.Grow(1),
				s.MinWidth(0),
				s.Gap(8),
				s.Align(s.Center),
				s.Wrap(true),
			).Children(func() {
				// Primary Single-Click tactile keycap (or dashed ghost chip if disabled)
				a.primaryKeycapPill(btn)

				// Secondary Double-Click pill (ONLY visible when configured!)
				ui.Show(func() bool {
					cur := a.snap.Get().Settings.ButtonMappings[btn].DoubleClick
					return cur != "" && cur != "none"
				}, func() {
					a.secondaryTriggerPill(btn, slotDouble, "2×", "双击", "Double", "双击")
				})

				// Secondary Long-Press pill (ONLY visible when configured!)
				ui.Show(func() bool {
					cur := a.snap.Get().Settings.ButtonMappings[btn].LongPress
					return cur != "" && cur != "none"
				}, func() {
					a.secondaryTriggerPill(btn, slotLong, "Hold", "长按", "Long", "长按")
				})

				// Quiet Hold Mode indicator pill (ONLY visible when != HoldOnce!)
				ui.Show(func() bool {
					m := a.snap.Get().Settings.ButtonMappings[btn].HoldMode
					return m != "" && m != atvv.HoldOnce
				}, func() {
					a.compactHoldPill(btn)
				})
			})

			// Element 4: Right-edge quiet '+' cascading menu button
			a.rowMoreMenuButton(btn)
		})
}

func (a *App) keycapPrefixLabel(prefixEN, prefixZH string) {
	ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
		ui.Text(a.t(prefixEN, prefixZH)).Style(
			s.FontSize(11.5),
			s.FontWeight(s.Medium),
			s.TextColor(s.Palette.TextMuted),
			s.NoWrap(true),
		)
		ui.Box().Style(s.Width(1), s.Height(12), s.Background(colorDivider), s.NoShrink(true))
	})
}

// keycapPillContent renders the shared peer content inside Single, Double, and Long keycaps:
// [optional muted trigger prefix + 1px divider] [14px muted Kubai icon] [12.5px primary label] [11px muted chevron].
func (a *App) keycapPillContent(
	btn atvv.RemoteButton,
	slot triggerSlot,
	showPrefix func() bool,
	prefixEN, prefixZH string,
) {
	ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
		if prefixEN != "" || prefixZH != "" {
			if showPrefix != nil {
				ui.Show(showPrefix, func() {
					a.keycapPrefixLabel(prefixEN, prefixZH)
				})
			} else {
				a.keycapPrefixLabel(prefixEN, prefixZH)
			}
		}
		kReactiveIcon(func() *ui.SVG {
			return actionPresetIcon(currentSlotPreset(a.snap.Get().Settings.ButtonMappings[btn], slot))
		}, 14, func() s.Color {
			return s.Palette.TextMuted
		})
		ui.Text(func() string {
			return formatPresetLabel(a.lang(), currentSlotPreset(a.snap.Get().Settings.ButtonMappings[btn], slot))
		}).Style(
			s.FontSize(12.5),
			s.FontWeight(s.Medium),
			s.TextColor(s.Palette.Text),
			s.NoWrap(true),
		)
		kIcon(kubaiChevronDown, 11, s.Palette.TextMuted)
	})
}

func (a *App) primaryKeycapPill(btn atvv.RemoteButton) {
	labelFn := func() string {
		lang := a.lang()
		return fmt.Sprintf("%s %s", formatButtonName(lang, btn), tr(lang, "Single", "单击"))
	}
	hasAction := func() bool {
		cur := a.snap.Get().Settings.ButtonMappings[btn].SingleClick
		return cur != "" && cur != "none"
	}
	hasPeerTrigger := func() bool {
		bm := a.snap.Get().Settings.ButtonMappings[btn]
		return (bm.DoubleClick != "" && bm.DoubleClick != "none") || (bm.LongPress != "" && bm.LongPress != "none")
	}

	ui.Show(hasAction, func() {
		ui.ButtonBase().
			Label(labelFn).
			Style(stKeycapPill).
			Menu(func(m *ui.Menu) {
				a.populateActionMenu(m, btn, slotSingle)
			}).
			Children(func() {
				a.keycapPillContent(btn, slotSingle, hasPeerTrigger, "1×", "单击")
			})
	}, func() {
		ui.ButtonBase().
			Label(labelFn).
			Style(stKeycapGhost).
			Menu(func(m *ui.Menu) {
				a.populateActionMenu(m, btn, slotSingle)
			}).
			Children(func() {
				ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
					ui.Text(a.t("Single", "单击")).Style(
						s.FontSize(12),
						s.FontWeight(s.Medium),
						s.TextColor(s.Palette.TextMuted),
						s.NoWrap(true),
					)
					kIcon(kubaiChevronDown, 11, s.Palette.TextMuted)
				})
			})
	})
}

func (a *App) secondaryTriggerPill(btn atvv.RemoteButton, slot triggerSlot, prefixEN, prefixZH, labelEN, labelZH string) {
	ui.ButtonBase().
		Label(func() string {
			lang := a.lang()
			return fmt.Sprintf("%s %s", formatButtonName(lang, btn), tr(lang, labelEN, labelZH))
		}).
		Tooltip(func() string {
			lang := a.lang()
			cur := currentSlotPreset(a.snap.Get().Settings.ButtonMappings[btn], slot)
			return fmt.Sprintf("%s · %s", tr(lang, labelEN, labelZH), formatPresetLabel(lang, cur))
		}).
		Style(stKeycapPill).
		Menu(func(m *ui.Menu) {
			a.populateActionMenu(m, btn, slot)
		}).
		Children(func() {
			a.keycapPillContent(btn, slot, nil, prefixEN, prefixZH)
		})
}

func (a *App) compactHoldPill(btn atvv.RemoteButton) {
	ui.ButtonBase().
		Label(func() string {
			lang := a.lang()
			return fmt.Sprintf("%s %s", formatButtonName(lang, btn), tr(lang, "Hold Mode", "按住模式"))
		}).
		Tooltip(func() string {
			lang := a.lang()
			m := a.snap.Get().Settings.ButtonMappings[btn].HoldMode
			if m == "" {
				m = atvv.HoldOnce
			}
			return fmt.Sprintf("%s: %s", tr(lang, "Hold Mode", "按住模式"), formatHoldMode(lang, m))
		}).
		Style(stHoldPill).
		Menu(func(m *ui.Menu) {
			a.populateHoldModeMenu(m, btn)
		}).
		Children(func() {
			ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
				kIcon(kubaiRepeat, 11, s.Palette.TextMuted)
				ui.Text(func() string {
					m := a.snap.Get().Settings.ButtonMappings[btn].HoldMode
					if m == "" {
						m = atvv.HoldOnce
					}
					return formatHoldModeShort(a.lang(), m)
				}).Style(
					s.FontSize(11),
					s.FontWeight(s.Medium),
					s.TextColor(s.Palette.TextMuted),
					s.NoWrap(true),
				)
			})
		})
}

func (a *App) rowMoreMenuButton(btn atvv.RemoteButton) {
	ui.ButtonBase().
		Label(func() string {
			lang := a.lang()
			return fmt.Sprintf("%s %s", formatButtonName(lang, btn), tr(lang, "More", "更多"))
		}).
		Tooltip(a.t("Configure Double-Click / Long-Press / Hold Mode", "配置双击 / 长按 / 按住模式")).
		Style(stRowPlusBtn).
		Menu(func(m *ui.Menu) {
			lang := a.langPeek()
			m.Submenu(tr(lang, "Double-Click", "双击"), func(sub *ui.Menu) {
				a.populateActionMenu(sub, btn, slotDouble)
			})
			m.Submenu(tr(lang, "Long-Press", "长按"), func(sub *ui.Menu) {
				a.populateActionMenu(sub, btn, slotLong)
			})
			m.Separator()
			m.Submenu(tr(lang, "Hold Mode", "按住模式"), func(sub *ui.Menu) {
				a.populateHoldModeMenu(sub, btn)
			})
		}).
		Children(func() {
			kIcon(kubaiPlus, 14, s.Palette.TextMuted)
		})
}

func (a *App) populateHoldModeMenu(m *ui.Menu, btn atvv.RemoteButton) {
	lang := a.langPeek()
	cur := a.snap.Peek().Settings.ButtonMappings[btn].HoldMode
	if cur == "" {
		cur = atvv.HoldOnce
	}
	for _, mode := range holdModeChoices {
		md := mode
		m.Item(formatHoldMode(lang, md)).
			Radio(cur == md).
			OnClick(func() {
				a.selectedButton.Set(btn)
				if a.ctrl == nil {
					return
				}
				a.ctrl.UpdateSettings(func(cfg *store.Settings) {
					bm := cfg.ButtonMappings[btn]
					bm.HoldMode = md
					cfg.ButtonMappings[btn] = bm
				})
			})
	}
}

// populateActionMenu builds a hierarchical cascading menu:
// Disabled -> Separator -> 4 Category Submenus (Basic Keys, Navigation & Scroll, System & Media, Mouse).
func (a *App) populateActionMenu(m *ui.Menu, btn atvv.RemoteButton, slot triggerSlot) {
	lang := a.langPeek()
	bm := a.snap.Peek().Settings.ButtonMappings[btn]
	cur := currentSlotPreset(bm, slot)
	isDisabled := cur == "" || cur == "none"

	m.Item(tr(lang, "Disabled", "禁用")).
		Trailing("—").
		Checked(isDisabled).
		OnClick(func() {
			a.assignButtonSlot(btn, slot, "none")
		})

	m.Separator()

	all := store.AllActionPresets()
	for _, cat := range actionMenuCategories {
		catID := cat
		catPresets := make([]store.ActionPreset, 0, 16)
		for _, p := range all {
			if p.Category == catID {
				catPresets = append(catPresets, p)
			}
		}
		if len(catPresets) == 0 {
			continue
		}
		m.Submenu(formatCategory(lang, catID), func(sub *ui.Menu) {
			for _, p := range catPresets {
				preset := p
				label := preset.LabelEN
				if lang == "zh-Hans" {
					label = preset.LabelZH
				}
				sub.Item(label).
					Trailing(preset.Badge).
					Checked(cur == preset.ID).
					OnClick(func() {
						a.assignButtonSlot(btn, slot, preset.ID)
					})
			}
		})
	}
}

func currentSlotPreset(bm store.ButtonMapping, slot triggerSlot) string {
	switch slot {
	case slotDouble:
		return bm.DoubleClick
	case slotLong:
		return bm.LongPress
	default:
		return bm.SingleClick
	}
}

func (a *App) assignButtonSlot(btn atvv.RemoteButton, slot triggerSlot, presetID string) {
	a.selectedButton.Set(btn)
	if a.ctrl == nil {
		return
	}
	val := presetID
	if presetID == "none" && slot != slotSingle {
		val = ""
	}
	a.ctrl.UpdateSettings(func(cfg *store.Settings) {
		bm := cfg.ButtonMappings[btn]
		switch slot {
		case slotDouble:
			bm.DoubleClick = val
		case slotLong:
			bm.LongPress = val
		default:
			bm.SingleClick = val
		}
		cfg.ButtonMappings[btn] = bm
	})
}
