package uiapp

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"xiaomi-remote/internal/store"
)

func (a *App) pageVoice(c *ui.Context) {
	ui.Column().Style(stPageContainer).Children(func() {
		a.pageHeader(
			"Voice Input",
			"语音输入",
			nil,
		)

		// Section 1: Canvas header -> 2 mode cards directly on canvas (ZERO outer wrapper card!)
		ui.Column().Style(stSection).Children(func() {
			ui.Text(a.t("Trigger Mode", "触发方式")).Style(stCanvasSectionTitle, s.Padding(0, 2))

			ui.Box().Style(
				s.Width(s.Fill),
				s.Columns(s.Repeat(2, s.Fr(1))),
				s.Gap(12),
				s.Align(s.Stretch),
			).Children(func() {
				a.voiceTriggerModeCard(
					false,
					kubaiMic,
					"Hold to Dictate",
					"按住说话",
					"Hold · Release",
					"按住说 · 松手停",
					"Kernel Fn",
					"内核直通",
					"Vokie · macOS Dictation",
					"Vokie · 系统听写 · 豆包",
				)
				a.voiceTriggerModeCard(
					true,
					kubaiAudioLines,
					"Tap to Toggle",
					"单击切换",
					"Tap On · Tap Off",
					"按一下开 · 再按一下关",
					"150ms Pre-roll",
					"150ms 预录",
					"Typeless",
					"Typeless",
				)
			})
		})

		// Section 2: Canvas header -> 5 key chips directly on canvas (ZERO outer wrapper card!)
		ui.Column().Style(stSection).Children(func() {
			ui.Text(a.t("Voice Trigger Shortcut", "语音触发快捷键")).Style(stCanvasSectionTitle, s.Padding(0, 2))

			ui.Row().Style(stWrapRow).Children(func() {
				modes := []string{"fn", "left_command", "right_command", "left_option", "right_option"}
				for _, m := range modes {
					mode := m
					active := func() bool {
						return a.snap.Get().Settings.VoiceKeyMode == mode
					}
					ui.ButtonBase().
						Style(stChip, s.Padding(7, 13), s.When(active, stChipActive)).
						OnClick(func() {
							if a.ctrl != nil {
								a.ctrl.UpdateSettings(func(cfg *store.Settings) {
									cfg.VoiceKeyMode = mode
								})
							}
						}).
						Children(func() {
							ui.Text(func() string {
								return formatVoiceKeyMode(a.lang(), mode)
							}).Style(s.FontSize(12.5))
						})
				}
			})
		})

		// Section 3: Virtual Microphone Route & Output Gain (1-layer Apple Settings depth!)
		a.audioOutputCard(c)

		// Section 4: Voice Test — Apple Voice Memos live waveform monitor + TextArea directly on canvas
		ui.Column().Style(stSection).Children(func() {
			ui.Row().Style(stSectionHeaderRow, s.Wrap(true)).Children(func() {
				ui.Text(a.t("Voice Test", "语音测试")).Style(stCanvasSectionTitle)

				ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
						kIcon(kubaiVolume2, 13, s.Palette.TextMuted)
						ui.Text(func() string {
							return fmt.Sprintf("%d%%", a.snap.Get().Settings.OutputVolumePercent)
						}).Style(stMonoMuted)
					})
					iconActionButton(kubaiTrash, 14, s.Palette.TextMuted, a.t("Clear", "清空"), func() {
						a.voiceScratchpad.Set("")
					})
				})
			})

			// Apple Voice Memos studio waveform (92 DIP scrolling ruler + mirrored 2px pill bars + red playhead).
			a.voiceWaveformMonitor(false)

			ui.TextArea(a.voiceScratchpad).
				Lines(5, 8).
				Placeholder(a.t(
					"Hold Voice key to test…",
					"按住语音键测试…",
				)).
				Style(
					s.Width(s.Fill),
					s.Background(colorCardBg),
					s.BorderWidth(1),
					s.BorderColor(colorHairline),
					s.Radius(12),
				)
		})
	})
}

func (a *App) voiceTriggerModeCard(
	simulateFnTap bool,
	icon *ui.SVG,
	titleEN, titleZH string,
	actionSpecEN, actionSpecZH string,
	techSpecEN, techSpecZH string,
	appsEN, appsZH string,
) {
	active := func() bool {
		return a.snap.Get().Settings.SimulateFnTap == simulateFnTap
	}

	ui.ButtonBase().
		Style(
			stCard,
			s.Height(s.Fill),
			s.Padding(15, 16),
			s.Align(s.Start),
			s.Cursor(s.CursorPointer),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
			s.When(active, stSelectableRowActive),
		).
		OnClick(func() {
			if a.ctrl == nil {
				return
			}
			a.ctrl.UpdateSettings(func(cfg *store.Settings) {
				cfg.SimulateFnTap = simulateFnTap
				if simulateFnTap {
					cfg.VoiceTool = "typeless"
				} else {
					cfg.VoiceTool = "other"
				}
			})
		}).
		Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(10), s.Align(s.Start)).Children(func() {
				// Row 1: Icon + Bold title + radio indicator
				ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
					ui.Row().Style(s.Gap(7), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
						kDynIcon(icon, 16, func() s.Color {
							if active() {
								return colorAccentFg
							}
							return s.Palette.TextMuted
						})
						ui.Text(a.t(titleEN, titleZH)).Style(
							s.FontSize(14),
							s.FontWeight(s.Bold),
							s.TextColor(s.Palette.Text),
							s.Grow(1),
							s.MinWidth(0),
						)
					})
					ui.Box().Style(
						s.Width(16),
						s.Height(16),
						s.Radius(999),
						s.NoShrink(true),
						s.BorderWidth(1.5),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.BorderColor(func() s.Color {
							if active() {
								return colorAccentFg
							}
							return s.Palette.Border
						}),
						s.Background(func() s.Color {
							if active() {
								return colorAccentFg
							}
							return s.Transparent
						}),
					).Children(func() {
						ui.Box().Style(
							s.Width(6),
							s.Height(6),
							s.Radius(999),
							s.Background(func() s.Color {
								if active() {
									return s.Hex("#FFFFFF")
								}
								return s.Transparent
							}),
						)
					})
				})

				// Row 2: Crisp visual pill micro-specs
				ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
					ui.Text(a.t(actionSpecEN, actionSpecZH)).Style(
						stPillBase,
						s.Background(func() s.Color {
							if active() {
								return colorAccentFg.Alpha(0.16)
							}
							return colorMutedBg
						}),
						s.TextColor(func() s.Color {
							if active() {
								return colorAccentFg
							}
							return s.Palette.Text
						}),
					)
					ui.Text(a.t(techSpecEN, techSpecZH)).Style(stPillMuted)
				})

				// Row 3: Quiet muted app examples
				ui.Text(a.t(appsEN, appsZH)).Style(
					stSmallMuted,
					s.Width(s.Fill),
					s.MinWidth(0),
				)
			})
		})
}
