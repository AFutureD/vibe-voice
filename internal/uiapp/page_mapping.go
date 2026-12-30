package uiapp

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"xiaomi-remote/internal/atvv"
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
		// Clean header bar (mapping enable toggle, timing thresholds, and reset live in Settings & Logs).
		a.pageHeader(
			"Button Mapping",
			"按键映射",
			func() {
				ui.Show(func() bool {
					return !a.snap.Get().Settings.CustomMappingEnabled
				}, func() {
					ui.Text(a.t("Paused", "已停用")).Style(stPillMuted)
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
						}
					})
				})
			})
		})

		// Split Workspace: Left FIXED frameless 3D Remote | Right Independent Scrollable Hardware-Zone Keycap List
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
										a.voiceInfoRow(rowRefs[b])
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

// remoteSilhouetteView renders the Blender 3D RC003 remote floating framelessly directly
// on the page canvas, dynamically sized proportionally so it fits cleanly across both
// 1060x758 and 900x620 viewports.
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
				a.remoteHotspotButton(btn, anchor, spec, winSize, onSelect)
			}
		})
	})
}

func (a *App) remoteHotspotButton(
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
func (a *App) voiceInfoRow(ref *ui.Element) {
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
// [3px floating left accent pill] [28px medallion] [button name] [Single / Double / Hold equal-tier chips] [on-demand '+' button].
func (a *App) buttonKeycapRow(btn atvv.RemoteButton, ref *ui.Element) {
	isSelected := func() bool { return a.selectedButton.Get() == btn }
	isPressed := func() bool { return a.snap.Get().ActiveButtons[btn] }
	hasDouble := func() bool {
		cur := a.snap.Get().Settings.ButtonMappings[btn].DoubleClick
		return cur != "" && cur != "none"
	}
	hasHold := func() bool {
		kind := a.snap.Get().Settings.ButtonMappings[btn].Hold.Kind
		return kind != "" && kind != atvv.HoldNone
	}
	hasUnsetSlot := func() bool {
		return !hasDouble() || !hasHold()
	}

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
			// Refined 3x20 floating vertical pill indicator, vertically centered with left inset so it never clips card corners.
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

			// Physical Button Medallion + Button Name (click selects row & highlights 3D remote).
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

			// 3 equal-tier gesture slots: Single Click (always), Double Click (when set), Hold (when set).
			ui.Row().Style(
				s.Grow(1),
				s.MinWidth(0),
				s.Gap(8),
				s.Align(s.Center),
				s.Wrap(true),
			).Children(func() {
				a.singleClickChip(btn, func() bool {
					return hasDouble() || hasHold()
				})

				ui.Show(hasDouble, func() {
					a.doubleClickChip(btn)
				})

				ui.Show(hasHold, func() {
					a.holdChip(btn)
				})
			})

			// Trailing '+' button shown only while Double-Click or Hold is unset.
			ui.Show(hasUnsetSlot, func() {
				a.rowAddMenuButton(btn)
			})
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

func (a *App) singleClickChip(btn atvv.RemoteButton, showPrefix func() bool) {
	labelFn := func() string {
		lang := a.lang()
		return fmt.Sprintf("%s %s", formatButtonName(lang, btn), tr(lang, "Single", "单击"))
	}
	hasAction := func() bool {
		cur := a.snap.Get().Settings.ButtonMappings[btn].SingleClick
		return cur != "" && cur != "none"
	}

	ui.Show(hasAction, func() {
		ui.ButtonBase().
			Label(labelFn).
			Style(stKeycapPill).
			Menu(func(m *ui.Menu) {
				a.populateSingleClickMenu(m, btn)
			}).
			Children(func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.Show(showPrefix, func() {
						a.keycapPrefixLabel("Tap", "单击")
					})
					kReactiveIcon(func() *ui.SVG {
						return actionPresetIcon(a.snap.Get().Settings.ButtonMappings[btn].SingleClick)
					}, 14, func() s.Color {
						return s.Palette.TextMuted
					})
					ui.Text(func() string {
						return formatPresetLabel(a.lang(), a.snap.Get().Settings.ButtonMappings[btn].SingleClick)
					}).Style(
						s.FontSize(12.5),
						s.FontWeight(s.Medium),
						s.TextColor(s.Palette.Text),
						s.NoWrap(true),
					)
					kIcon(kubaiChevronDown, 11, s.Palette.TextMuted)
				})
			})
	}, func() {
		ui.ButtonBase().
			Label(labelFn).
			Style(stKeycapGhost).
			Menu(func(m *ui.Menu) {
				a.populateSingleClickMenu(m, btn)
			}).
			Children(func() {
				ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
					ui.Text(a.t("Tap", "单击")).Style(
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

func (a *App) doubleClickChip(btn atvv.RemoteButton) {
	ui.ButtonBase().
		Label(func() string {
			lang := a.lang()
			return fmt.Sprintf("%s %s", formatButtonName(lang, btn), tr(lang, "Double", "双击"))
		}).
		Tooltip(func() string {
			lang := a.lang()
			cur := a.snap.Get().Settings.ButtonMappings[btn].DoubleClick
			return fmt.Sprintf("%s · %s", tr(lang, "Double-Click", "双击"), formatPresetLabel(lang, cur))
		}).
		Style(stKeycapPill).
		Menu(func(m *ui.Menu) {
			a.populateDoubleClickMenu(m, btn)
		}).
		Children(func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				a.keycapPrefixLabel("Double", "双击")
				kReactiveIcon(func() *ui.SVG {
					return actionPresetIcon(a.snap.Get().Settings.ButtonMappings[btn].DoubleClick)
				}, 14, func() s.Color {
					return s.Palette.TextMuted
				})
				ui.Text(func() string {
					return formatPresetLabel(a.lang(), a.snap.Get().Settings.ButtonMappings[btn].DoubleClick)
				}).Style(
					s.FontSize(12.5),
					s.FontWeight(s.Medium),
					s.TextColor(s.Palette.Text),
					s.NoWrap(true),
				)
				kIcon(kubaiChevronDown, 11, s.Palette.TextMuted)
			})
		})
}

// holdChip renders the equal-tier Hold chip for all 3 HoldKind sub-modes:
// 1. HoldRepeatSingle: [Hold | ↻ Repeat ▾] / [按住 | ↻ 连发 ▾]
// 2. HoldTrigger:      [Long | icon Action (↻) ▾] / [长按 | icon 动作 (↻) ▾]
// 3. HoldKeep:         [Hold Key ▾] / [按住保持 ▾] (same key) or [Hold Key | icon Action ▾] / [按住保持 | icon 动作 ▾] (dedicated)
func (a *App) holdChip(btn atvv.RemoteButton) {
	isRepeatSingle := func() bool {
		return a.snap.Get().Settings.ButtonMappings[btn].Hold.Kind == atvv.HoldRepeatSingle
	}
	isTrigger := func() bool {
		return a.snap.Get().Settings.ButtonMappings[btn].Hold.Kind == atvv.HoldTrigger
	}
	isTriggerRepeat := func() bool {
		h := a.snap.Get().Settings.ButtonMappings[btn].Hold
		return h.Kind == atvv.HoldTrigger && h.Repeat
	}
	isKeep := func() bool {
		return a.snap.Get().Settings.ButtonMappings[btn].Hold.Kind == atvv.HoldKeep
	}
	isKeepDedicated := func() bool {
		bm := a.snap.Get().Settings.ButtonMappings[btn]
		return bm.Hold.Kind == atvv.HoldKeep &&
			bm.Hold.Action != "" && bm.Hold.Action != "none" && bm.Hold.Action != bm.SingleClick
	}

	ui.ButtonBase().
		Label(func() string {
			lang := a.lang()
			return fmt.Sprintf("%s %s", formatButtonName(lang, btn), tr(lang, "Hold", "长按"))
		}).
		Tooltip(func() string {
			lang := a.lang()
			bm := a.snap.Get().Settings.ButtonMappings[btn]
			switch bm.Hold.Kind {
			case atvv.HoldRepeatSingle:
				return fmt.Sprintf("%s · %s", tr(lang, "Hold", "长按"), formatHoldKind(lang, atvv.HoldRepeatSingle))
			case atvv.HoldTrigger:
				actionLbl := formatPresetLabel(lang, bm.Hold.Action)
				if bm.Hold.Repeat {
					return fmt.Sprintf("%s · %s (%s)", formatHoldKind(lang, atvv.HoldTrigger), actionLbl, tr(lang, "Repeat While Held", "长按持续连发"))
				}
				return fmt.Sprintf("%s · %s", formatHoldKind(lang, atvv.HoldTrigger), actionLbl)
			case atvv.HoldKeep:
				if bm.Hold.Action != "" && bm.Hold.Action != "none" && bm.Hold.Action != bm.SingleClick {
					return fmt.Sprintf("%s · %s", formatHoldKind(lang, atvv.HoldKeep), formatPresetLabel(lang, bm.Hold.Action))
				}
				return fmt.Sprintf("%s · %s (%s)", formatHoldKind(lang, atvv.HoldKeep), tr(lang, "Hold Tap Key", "保持当前单击键"), formatPresetLabel(lang, bm.EffectiveHoldKeepAction()))
			default:
				return tr(lang, "Hold", "长按")
			}
		}).
		Style(stKeycapPill).
		Menu(func(m *ui.Menu) {
			a.populateHoldMenu(m, btn, true)
		}).
		Children(func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				// 1. Repeat Tap (HoldRepeatSingle)
				ui.Show(isRepeatSingle, func() {
					ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
						a.keycapPrefixLabel("Hold", "按住")
						kIcon(kubaiRepeat, 13, s.Palette.TextMuted)
						ui.Text(a.t("Repeat", "连发")).Style(
							s.FontSize(12.5),
							s.FontWeight(s.Medium),
							s.TextColor(s.Palette.Text),
							s.NoWrap(true),
						)
					})
				})

				// 2. Long Press (HoldTrigger)
				ui.Show(isTrigger, func() {
					ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
						a.keycapPrefixLabel("Long", "长按")
						kReactiveIcon(func() *ui.SVG {
							return actionPresetIcon(a.snap.Get().Settings.ButtonMappings[btn].Hold.Action)
						}, 14, func() s.Color {
							return s.Palette.TextMuted
						})
						ui.Text(func() string {
							return formatPresetLabel(a.lang(), a.snap.Get().Settings.ButtonMappings[btn].Hold.Action)
						}).Style(
							s.FontSize(12.5),
							s.FontWeight(s.Medium),
							s.TextColor(s.Palette.Text),
							s.NoWrap(true),
						)
						ui.Show(isTriggerRepeat, func() {
							kIcon(kubaiRepeat, 12, s.Palette.TextMuted)
						})
					})
				})

				// 3. Hold Key (HoldKeep)
				ui.Show(isKeep, func() {
					ui.Show(isKeepDedicated, func() {
						ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
							a.keycapPrefixLabel("Hold Key", "按住保持")
							kReactiveIcon(func() *ui.SVG {
								return actionPresetIcon(a.snap.Get().Settings.ButtonMappings[btn].Hold.Action)
							}, 14, func() s.Color {
								return s.Palette.TextMuted
							})
							ui.Text(func() string {
								return formatPresetLabel(a.lang(), a.snap.Get().Settings.ButtonMappings[btn].Hold.Action)
							}).Style(
								s.FontSize(12.5),
								s.FontWeight(s.Medium),
								s.TextColor(s.Palette.Text),
								s.NoWrap(true),
							)
						})
					}, func() {
						ui.Text(a.t("Hold Key", "按住保持")).Style(
							s.FontSize(12.5),
							s.FontWeight(s.Medium),
							s.TextColor(s.Palette.Text),
							s.NoWrap(true),
						)
					})
				})

				kIcon(kubaiChevronDown, 11, s.Palette.TextMuted)
			})
		})
}

func (a *App) rowAddMenuButton(btn atvv.RemoteButton) {
	ui.ButtonBase().
		Label(func() string {
			lang := a.lang()
			return fmt.Sprintf("%s %s", formatButtonName(lang, btn), tr(lang, "Add", "添加"))
		}).
		Tooltip(a.t("Add Double-Click or Hold", "添加双击或长按")).
		Style(stRowPlusBtn).
		Menu(func(m *ui.Menu) {
			lang := a.langPeek()
			bm := a.snap.Peek().Settings.ButtonMappings[btn]
			doubleUnset := bm.DoubleClick == "" || bm.DoubleClick == "none"
			holdUnset := bm.Hold.Kind == "" || bm.Hold.Kind == atvv.HoldNone

			if doubleUnset {
				m.Submenu(tr(lang, "Double-Click", "双击"), func(sub *ui.Menu) {
					a.populateActionCategories(sub, "", func(presetID string) {
						a.assignDoubleClick(btn, presetID)
					}, nil)
				})
			}
			if holdUnset {
				m.Submenu(tr(lang, "Hold", "长按"), func(sub *ui.Menu) {
					a.populateHoldMenu(sub, btn, false)
				})
			}
		}).
		Children(func() {
			kIcon(kubaiPlus, 14, s.Palette.TextMuted)
		})
}

func (a *App) populateSingleClickMenu(m *ui.Menu, btn atvv.RemoteButton) {
	lang := a.langPeek()
	cur := a.snap.Peek().Settings.ButtonMappings[btn].SingleClick
	isDisabled := cur == "" || cur == "none"

	m.Item(tr(lang, "Disabled", "禁用")).
		Trailing("—").
		Checked(isDisabled).
		OnClick(func() {
			a.assignSingleClick(btn, "none")
		})
	m.Separator()
	a.populateActionCategories(m, cur, func(presetID string) {
		a.assignSingleClick(btn, presetID)
	}, nil)
}

func (a *App) populateDoubleClickMenu(m *ui.Menu, btn atvv.RemoteButton) {
	lang := a.langPeek()
	cur := a.snap.Peek().Settings.ButtonMappings[btn].DoubleClick

	m.Item(tr(lang, "Remove Double-Click", "移除双击")).
		Danger().
		OnClick(func() {
			a.assignDoubleClick(btn, "")
		})
	m.Separator()
	a.populateActionCategories(m, cur, func(presetID string) {
		a.assignDoubleClick(btn, presetID)
	}, nil)
}

// populateHoldMenu builds the cascading menu for the 3 Hold sub-modes:
// 1. Repeat Tap (HoldRepeatSingle)
// 2. Long Press (HoldTrigger) -> categorized action submenu (+ Repeat While Held toggle when active)
// 3. Hold Key (HoldKeep) -> Hold Tap Key + separator + holdable categorized action submenus
// When allowRemove is true (opened from the Hold chip), appends Remove Hold at the bottom.
func (a *App) populateHoldMenu(m *ui.Menu, btn atvv.RemoteButton, allowRemove bool) {
	lang := a.langPeek()
	bm := a.snap.Peek().Settings.ButtonMappings[btn]
	hasSingle := bm.SingleClick != "" && bm.SingleClick != "none"

	m.Item(formatHoldKind(lang, atvv.HoldRepeatSingle)).
		Checked(bm.Hold.Kind == atvv.HoldRepeatSingle).
		Disabled(!hasSingle).
		OnClick(func() {
			a.assignHold(btn, store.HoldConfig{Kind: atvv.HoldRepeatSingle})
		})

	m.Submenu(formatHoldKind(lang, atvv.HoldTrigger), func(sub *ui.Menu) {
		activeAction := ""
		if bm.Hold.Kind == atvv.HoldTrigger {
			activeAction = bm.Hold.Action
		}
		a.populateActionCategories(sub, activeAction, func(presetID string) {
			keepRepeat := bm.Hold.Kind == atvv.HoldTrigger && bm.Hold.Repeat
			a.assignHold(btn, store.HoldConfig{
				Kind:   atvv.HoldTrigger,
				Action: presetID,
				Repeat: keepRepeat,
			})
		}, nil)
	}).Checked(bm.Hold.Kind == atvv.HoldTrigger)

	if allowRemove && bm.Hold.Kind == atvv.HoldTrigger {
		m.Item(tr(lang, "Repeat While Held", "长按持续连发")).
			Checked(bm.Hold.Repeat).
			OnClick(func() {
				a.assignHold(btn, store.HoldConfig{
					Kind:   atvv.HoldTrigger,
					Action: bm.Hold.Action,
					Repeat: !bm.Hold.Repeat,
				})
			})
	}

	m.Submenu(formatHoldKind(lang, atvv.HoldKeep), func(sub *ui.Menu) {
		singlePreset, singleOK := store.FindActionPreset(bm.SingleClick)
		canHoldSingle := singleOK && hasSingle && singlePreset.SupportsHoldKeep()
		isSameKeyActive := bm.Hold.Kind == atvv.HoldKeep &&
			(bm.Hold.Action == "" || bm.Hold.Action == "none" || bm.Hold.Action == bm.SingleClick)

		it := sub.Item(tr(lang, "Hold Tap Key", "保持当前单击键")).
			Checked(isSameKeyActive).
			Disabled(!canHoldSingle).
			OnClick(func() {
				a.assignHold(btn, store.HoldConfig{Kind: atvv.HoldKeep})
			})
		if canHoldSingle && singlePreset.Badge != "" {
			it.Trailing(singlePreset.Badge)
		}

		sub.Separator()

		activeDedicated := ""
		if bm.Hold.Kind == atvv.HoldKeep && bm.Hold.Action != "" && bm.Hold.Action != "none" && bm.Hold.Action != bm.SingleClick {
			activeDedicated = bm.Hold.Action
		}
		a.populateActionCategories(sub, activeDedicated, func(presetID string) {
			action := presetID
			if presetID == bm.SingleClick {
				action = ""
			}
			a.assignHold(btn, store.HoldConfig{
				Kind:   atvv.HoldKeep,
				Action: action,
			})
		}, func(p store.ActionPreset) bool {
			return p.SupportsHoldKeep()
		})
	}).Checked(bm.Hold.Kind == atvv.HoldKeep)

	if allowRemove {
		m.Separator()
		m.Item(tr(lang, "Remove Hold", "移除长按")).
			Danger().
			OnClick(func() {
				a.assignHold(btn, store.HoldConfig{Kind: atvv.HoldNone})
			})
	}
}

// populateActionCategories appends the 4 categorized action submenus, optionally filtered by predicate.
func (a *App) populateActionCategories(m *ui.Menu, activeID string, onSelect func(presetID string), filter func(store.ActionPreset) bool) {
	lang := a.langPeek()
	all := store.AllActionPresets()
	for _, cat := range actionMenuCategories {
		catID := cat
		catPresets := make([]store.ActionPreset, 0, 16)
		for _, p := range all {
			if p.Category != catID {
				continue
			}
			if filter != nil && !filter(p) {
				continue
			}
			catPresets = append(catPresets, p)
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
					Checked(activeID != "" && activeID == preset.ID).
					OnClick(func() {
						onSelect(preset.ID)
					})
			}
		})
	}
}

func (a *App) assignSingleClick(btn atvv.RemoteButton, presetID string) {
	a.selectedButton.Set(btn)
	if a.ctrl == nil {
		return
	}
	a.ctrl.UpdateSettings(func(cfg *store.Settings) {
		bm := cfg.ButtonMappings[btn]
		bm.SingleClick = presetID
		cfg.ButtonMappings[btn] = bm
	})
}

func (a *App) assignDoubleClick(btn atvv.RemoteButton, presetID string) {
	a.selectedButton.Set(btn)
	if a.ctrl == nil {
		return
	}
	val := presetID
	if val == "none" {
		val = ""
	}
	a.ctrl.UpdateSettings(func(cfg *store.Settings) {
		bm := cfg.ButtonMappings[btn]
		bm.DoubleClick = val
		cfg.ButtonMappings[btn] = bm
	})
}

func (a *App) assignHold(btn atvv.RemoteButton, hold store.HoldConfig) {
	a.selectedButton.Set(btn)
	if a.ctrl == nil {
		return
	}
	a.ctrl.UpdateSettings(func(cfg *store.Settings) {
		bm := cfg.ButtonMappings[btn]
		bm.Hold = hold
		cfg.ButtonMappings[btn] = bm
	})
}
