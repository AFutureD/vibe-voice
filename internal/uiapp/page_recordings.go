package uiapp

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"xiaomi-remote/internal/atvv"
	"xiaomi-remote/internal/bridge"
	"xiaomi-remote/internal/store"
)

func (a *App) pageRecordings(c *ui.Context) {
	ui.Column().Style(stPageContainer).Children(func() {
		a.pageHeader(
			"Recordings",
			"本地录音",
			nil,
		)

		// Single clean top toggle surface directly on canvas
		ui.Row().Style(stCard, s.Padding(13, 16), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12)).Children(func() {
			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Grow(1), s.MinWidth(0), s.Wrap(true)).Children(func() {
				kIcon(kubaiShieldLock, 16, colorSuccessFg)
				ui.Text(a.t("Save Local Recordings", "保存本地录音")).Style(stSectionTitle)
				ui.Text(a.t("Local", "本地")).Style(stPillSuccess)
				ui.Text("16 kHz WAV").Style(stPillMuted)
			})

			a.syncedSwitch(
				a.t("Save Local Recordings", "保存本地录音"),
				func(snap bridge.Snapshot) bool { return snap.Settings.SaveRecordings },
				func(on bool) {
					if a.ctrl != nil {
						a.ctrl.UpdateSettings(func(cfg *store.Settings) {
							cfg.SaveRecordings = on
						})
					}
				},
			)
		})

		// Section: Canvas header -> ONE hairline-divided surface (or single empty surface)
		ui.Column().Style(stSection).Children(func() {
			ui.Row().Style(stSectionHeaderRow).Children(func() {
				ui.Text(a.t("Saved Clips", "录音列表")).Style(stCanvasSectionTitle)
				ui.Text(func() string {
					n := len(a.snap.Get().Recordings)
					return fmt.Sprintf(tr(a.lang(), "%d clips", "%d 条"), n)
				}).Style(stPillMuted)
			})

			ui.Show(func() bool {
				return len(a.snap.Get().Recordings) > 0
			}, func() {
				ui.Column().Style(stSurfaceGroup).Children(func() {
					ui.For(func() []store.RecordingManifest {
						return a.snap.Get().Recordings
					}, func(rec store.RecordingManifest) string {
						return rec.ID
					}, func(rec store.RecordingManifest) {
						isPlaying := func() bool {
							return a.snap.Get().PlayingRecordingID == rec.ID
						}
						ts := rec.StartedAt.Local().Format("2006-01-02 15:04:05")
						durSec := float64(rec.DurationMs) / 1000.0
						modelLabel := string(rec.RemoteModel)
						if modelLabel == "" || rec.RemoteModel == atvv.ModelUnknown {
							modelLabel = "ATVV"
						}

						ui.Column().Style(s.Width(s.Fill), s.Gap(0)).Children(func() {
							ui.Row().Style(
								s.Width(s.Fill),
								s.Padding(12, 14),
								s.Align(s.Center),
								s.Justify(s.SpaceBetween),
								s.Gap(10),
								s.Wrap(true),
								s.BorderWidth(0, 0, 1, 0),
								s.BorderColor(colorDivider),
							).Children(func() {
								ui.Column().Style(s.Grow(1), s.MinWidth(220), s.Gap(3)).Children(func() {
									ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
										ui.Text(ts).Style(stMonoText, s.FontWeight(s.Semibold))
										ui.Text(modelLabel).Style(stPillOrange)
										ui.Text(formatDuration(durSec)).Style(stPillAccent)
										ui.Text(formatBytes(rec.ByteCount)).Style(stPillMuted)
									})
									ui.Text(func() string {
										name := rec.RemoteName
										if name == "" {
											name = tr(a.lang(), "Xiaomi Remote", "小米遥控器")
										}
										return fmt.Sprintf("%s · %s · %s", name, formatStopReason(a.lang(), rec.StopReason), rec.RelativePath)
									}).Style(stSmallMuted)
								})

								// Crisp icon-only actions (Play/Stop, Copy Path, Delete)
								ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
									playLabel := func() string {
										lang := a.lang()
										if isPlaying() {
											return tr(lang, "Stop", "停止")
										}
										return tr(lang, "Play", "播放")
									}
									ui.ButtonBase().
										Label(playLabel).
										Tooltip(playLabel).
										Style(stIconButton).
										OnClick(func() {
											if a.ctrl == nil {
												return
											}
											if a.snap.Peek().PlayingRecordingID == rec.ID {
												a.ctrl.StopRecordingPlayback()
											} else if err := a.ctrl.PlayRecording(rec.ID); err != nil {
												c.Toast(err.Error())
											}
										}).
										Children(func() {
											kReactiveIcon(func() *ui.SVG {
												if isPlaying() {
													return kubaiStop
												}
												return kubaiPlay
											}, 14, func() s.Color {
												if isPlaying() {
													return colorMiOrange
												}
												return s.Palette.Text
											})
										})

									iconActionButton(kubaiCopy, 14, s.Palette.TextMuted, a.t("Copy Path", "复制路径"), func() {
										c.WriteClipboard(rec.RelativePath)
										c.Toast(tr(a.langPeek(), "Copied recording path", "已复制录音路径"))
									})

									iconDangerButton(kubaiTrash, 14, colorDangerFg, a.t("Delete", "删除"), func() {
										if a.ctrl == nil {
											return
										}
										if err := a.ctrl.DeleteRecording(rec.ID); err != nil {
											c.Toast(err.Error())
										} else {
											c.Toast(tr(a.langPeek(), "Deleted recording", "已删除录音"))
										}
									})
								})
							})
						})
					})
				})
			}, func() {
				ui.Column().Style(stCard, s.Align(s.Center), s.Padding(28), s.Gap(6)).Children(func() {
					kIcon(kubaiAudioLines, 22, s.Palette.TextMuted)
					ui.Text(a.t("No Recordings", "暂无录音")).Style(stMutedText)
				})
			})
		})
	})
}
