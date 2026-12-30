package uiapp

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"xiaomi-remote/internal/atvv"
	"xiaomi-remote/internal/bridge"
	"xiaomi-remote/internal/store"
)

type keyedLogEntry struct {
	Key   string
	Entry bridge.LogEntry
}

func (a *App) pageSettings(c *ui.Context) {
	ui.Column().Style(stPageContainer).Children(func() {
		a.pageHeader(
			"Settings & Logs",
			"设置与日志",
			nil,
		)

		// Section 1: Permissions — Canvas header (+ refresh icon) -> ONE hairline-divided grouped list
		ui.Column().Style(stSection).Children(func() {
			ui.Row().Style(stSectionHeaderRow).Children(func() {
				ui.Text(a.t("Permissions", "权限")).Style(stCanvasSectionTitle)
				iconActionButton(kubaiRotateCw, 13, s.Palette.TextMuted, a.t("Refresh", "刷新"), func() {
					if a.ctrl != nil {
						a.ctrl.RefreshPermissions()
					}
				})
			})

			ui.Column().Style(stSurfaceGroup).Children(func() {
				a.permissionRow(c,
					"Bluetooth", "蓝牙",
					"bluetooth",
					func(snap bridge.Snapshot) string { return snap.Permissions.Bluetooth },
				)
				insetDivider(14)
				a.permissionRow(c,
					"Input Monitoring", "输入监控",
					"input_monitoring",
					func(snap bridge.Snapshot) string { return snap.Permissions.InputMonitoring },
				)
				insetDivider(14)
				a.permissionRow(c,
					"Accessibility", "辅助功能",
					"accessibility",
					func(snap bridge.Snapshot) string { return snap.Permissions.Accessibility },
				)
			})
		})

		// Section 2: General — ONE unified hairline-divided macOS Settings group
		// merging Language, Configuration Backup, and collapsible Hardware & Audio Diagnostics!
		ui.Column().Style(stSection).Children(func() {
			ui.Text(a.t("General", "通用")).Style(stCanvasSectionTitle, s.Padding(0, 2))

			ui.Column().Style(stSurfaceGroup).Children(func() {
				// Row 1: Language
				ui.Row().Style(s.Width(s.Fill), s.Padding(11, 14), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Wrap(true), s.Gap(10)).Children(func() {
					ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
						kIcon(kubaiLanguages, 15, s.Palette.TextMuted)
						ui.Text(a.t("Language", "界面语言")).Style(s.FontSize(13), s.FontWeight(s.Medium))
					})

					ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
						a.langChoiceChip("system", "System", "跟随系统")
						a.langChoiceChip("zh-Hans", "简体中文", "简体中文")
						a.langChoiceChip("en", "English", "English")
					})
				})

				insetDivider(14)

				// Row 2: Software Update
				a.softwareUpdateRow()

				insetDivider(14)

				// Row 3: Configuration Backup (+ inline collapsible JSON paste area)
				ui.Column().Style(s.Width(s.Fill), s.Padding(11, 14), s.Gap(10)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Wrap(true), s.Gap(8)).Children(func() {
						ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
							kIcon(kubaiDownload, 15, s.Palette.TextMuted)
							ui.Text(a.t("Configuration Backup", "配置备份")).Style(s.FontSize(13), s.FontWeight(s.Medium))
						})

						ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
							ui.ButtonBase().
								Label(a.t("Export JSON", "导出 JSON")).
								Style(stActionChipBtn).
								OnClick(func() {
									if a.ctrl == nil {
										return
									}
									raw, err := a.ctrl.ExportConfig()
									if err != nil {
										a.setImportFeedback(true, err.Error(), err.Error())
										return
									}
									txt := string(raw)
									a.importJSON.Set(txt)
									c.WriteClipboard(txt)
									enMsg := "Exported JSON to clipboard"
									zhMsg := "已导出 JSON 到剪贴板"
									a.setImportFeedback(false, enMsg, zhMsg)
									c.Toast(tr(a.langPeek(), enMsg, zhMsg))
								}).
								Children(func() {
									kIcon(kubaiExport, 13, s.Palette.TextMuted)
									ui.Text(a.t("Export JSON", "导出 JSON")).Style(s.FontSize(12), s.FontWeight(s.Medium))
								})

							ui.ButtonBase().
								Label(a.t("Import JSON", "导入 JSON")).
								Style(stActionChipBtn).
								OnClick(func() {
									a.importExpanded.Set(!a.importExpanded.Peek())
								}).
								Children(func() {
									kIcon(kubaiImport, 13, s.Palette.TextMuted)
									ui.Text(a.t("Import JSON", "导入 JSON")).Style(s.FontSize(12), s.FontWeight(s.Medium))
								})
						})
					})

					ui.Show(func() bool {
						return a.importExpanded.Get()
					}, func() {
						ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
							ui.TextArea(a.importJSON).
								Lines(4, 6).
								Placeholder(a.t("JSON…", "粘贴 JSON…")).
								Style(s.Width(s.Fill), s.Font("Menlo"), s.FontSize(11.5))

							ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
								ui.ButtonBase().
									Label(a.t("Paste", "粘贴")).
									Style(stActionChipBtn).
									OnClick(func() {
										clip := c.Clipboard().Text()
										if strings.TrimSpace(clip) == "" {
											c.Toast(tr(a.langPeek(), "Clipboard empty", "剪贴板为空"))
											return
										}
										a.importJSON.Set(clip)
									}).
									Children(func() {
										kIcon(kubaiClipboardPaste, 13, s.Palette.TextMuted)
										ui.Text(a.t("Paste", "粘贴")).Style(s.FontSize(12), s.FontWeight(s.Medium))
									})

								ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
									ui.Button(a.t("Cancel", "取消")).OnClick(func() {
										a.importExpanded.Set(false)
									})

									ui.PrimaryButton(a.t("Apply", "确认导入")).OnClick(func() {
										if a.ctrl == nil {
											return
										}
										raw := strings.TrimSpace(a.importJSON.Peek())
										if raw == "" {
											a.setImportFeedback(true, "Empty JSON", "JSON 为空")
											return
										}
										rep, err := a.ctrl.ImportConfig([]byte(raw))
										if err != nil {
											a.setImportFeedback(true, err.Error(), err.Error())
											return
										}
										enSummary := fmt.Sprintf("Imported %d fields (%d rejected)", len(rep.ImportedFields), len(rep.Rejected))
										zhSummary := fmt.Sprintf("已导入 %d 项配置（拒绝 %d 项）", len(rep.ImportedFields), len(rep.Rejected))
										if len(rep.Rejected) > 0 {
											extra := " · " + strings.Join(rep.Rejected, "; ")
											enSummary += extra
											zhSummary += extra
										}
										a.setImportFeedback(false, enSummary, zhSummary)
										a.importExpanded.Set(false)
										c.Toast(tr(a.langPeek(), "Configuration imported", "配置已导入"))
									})
								})
							})
						})
					})

					ui.Show(func() bool {
						return a.importFeedbackEN.Get() != "" || a.importFeedbackZH.Get() != ""
					}, func() {
						ui.Text(func() string {
							return tr(a.lang(), a.importFeedbackEN.Get(), a.importFeedbackZH.Get())
						}).Style(
							s.FontSize(12),
							s.FontWeight(s.Medium),
							s.TextColor(func() s.Color {
								if a.importIsError.Get() {
									return colorDangerFg
								}
								return colorSuccessFg
							}),
						)
					})
				})

				insetDivider(14)

				// Row 4: Collapsible Hardware & Audio Diagnostics (inside the unified General group!)
				a.hardwareDiagnosticsRow(c)
			})
		})

		// Section 3: Button Mapping — single-layer macOS Settings group
		ui.Column().Style(stSection).Children(func() {
			ui.Text(a.t("Button Mapping", "按键映射")).Style(stCanvasSectionTitle, s.Padding(0, 2))

			ui.Column().Style(stSurfaceGroup).Children(func() {
				// Row 1: Custom Mapping toggle
				ui.Row().Style(s.Width(s.Fill), s.Padding(11, 14), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
					ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
						kIcon(kubaiGamepad, 15, s.Palette.TextMuted)
						ui.Text(a.t("Custom Mapping", "启用自定义映射")).Style(s.FontSize(13), s.FontWeight(s.Medium))
					})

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
				})

				insetDivider(14)

				// Row 2: Double-Click & Long-Press timing thresholds (expandable 300/550ms controls)
				ui.Column().Style(s.Width(s.Fill), s.Padding(11, 14), s.Gap(10)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Wrap(true), s.Gap(10)).Children(func() {
						ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
							kIcon(kubaiSliders, 15, s.Palette.TextMuted)
							ui.Text(a.t("Double-Click & Long-Press", "双击与长按阈值")).Style(s.FontSize(13), s.FontWeight(s.Medium))
						})

						speedActive := func() bool { return a.speedExpanded.Get() }
						ui.ButtonBase().
							Label(a.t("Button Speed", "按键速度")).
							Tooltip(a.t("Double-Click & Long-Press", "双击与长按阈值")).
							Style(stChip, s.Padding(5, 9), s.NoShrink(true), s.When(speedActive, stChipActive)).
							OnClick(func() { a.speedExpanded.Set(!a.speedExpanded.Peek()) }).
							Children(func() {
								ui.Row().Style(s.Gap(5), s.Align(s.Center)).Children(func() {
									ui.Text(func() string {
										cfg := a.snap.Get().Settings
										return fmt.Sprintf("%d/%dms", cfg.DoubleClickMs, cfg.LongPressMs)
									}).Style(s.FontSize(11.5), s.FontWeight(s.Medium), s.Font("Menlo"), s.NoWrap(true))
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
					})

					ui.Show(func() bool {
						return a.speedExpanded.Get()
					}, func() {
						ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
							ui.Divider()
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
										ui.Button("-50").Label(a.t("Decrease Double-Click", "减少双击阈值")).Style(s.Padding(4, 8), s.NoShrink(true)).OnClick(func() {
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
										ui.Button("+50").Label(a.t("Increase Double-Click", "增加双击阈值")).Style(s.Padding(4, 8), s.NoShrink(true)).OnClick(func() {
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
										ui.Button("-50").Label(a.t("Decrease Long-Press", "减少长按阈值")).Style(s.Padding(4, 8), s.NoShrink(true)).OnClick(func() {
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
										ui.Button("+50").Label(a.t("Increase Long-Press", "增加长按阈值")).Style(s.Padding(4, 8), s.NoShrink(true)).OnClick(func() {
											a.stepLongPress(50)
										})
									})
								})
							})
						})
					})
				})

				insetDivider(14)

				// Row 3: Restore Defaults
				ui.Row().Style(s.Width(s.Fill), s.Padding(11, 14), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
					ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
						kIcon(kubaiRotateCcw, 15, s.Palette.TextMuted)
						ui.Text(a.t("Restore Defaults", "恢复默认映射")).Style(s.FontSize(13), s.FontWeight(s.Medium))
					})

					ui.ButtonBase().
						Label(a.t("Restore Defaults", "恢复默认")).
						Tooltip(a.t("Restore Defaults", "恢复默认映射")).
						Style(stActionChipBtn).
						OnClick(func() {
							if a.ctrl != nil {
								a.ctrl.RestoreDefaultMappings()
								c.Toast(tr(a.langPeek(), "Restored default button mappings", "已恢复默认按键映射"))
							}
						}).
						Children(func() {
							kIcon(kubaiRotateCcw, 13, s.Palette.TextMuted)
							ui.Text(a.t("Reset", "恢复默认")).Style(s.FontSize(12), s.FontWeight(s.Medium))
						})
				})
			})
		})

		// Section 4: Runtime Logs — Canvas header (+ count + copy/clear) -> ONE clean white log surface
		ui.Column().Style(stSection).Children(func() {
			ui.Row().Style(stSectionHeaderRow, s.Wrap(true)).Children(func() {
				ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Text(a.t("Runtime Logs", "运行日志")).Style(stCanvasSectionTitle)
					ui.Text(func() string {
						return fmt.Sprintf("%d", len(a.snap.Get().Logs))
					}).Style(stPillMuted, s.Font("Menlo"))
				})

				ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
					iconActionButton(kubaiCopy, 13, s.Palette.TextMuted, a.t("Copy", "复制"), func() {
						logs := a.snap.Peek().Logs
						var sb strings.Builder
						for _, entry := range logs {
							fmt.Fprintf(&sb, "%s [%s] [%s] %s\n",
								entry.Timestamp.Local().Format("15:04:05"),
								strings.ToUpper(entry.Level),
								entry.Category,
								entry.Message,
							)
						}
						c.WriteClipboard(sb.String())
						c.Toast(tr(a.langPeek(), "Copied logs", "已复制日志"))
					})

					iconDangerButton(kubaiTrash, 13, colorDangerFg, a.t("Clear", "清空"), func() {
						if a.ctrl != nil {
							a.ctrl.ClearLogs()
						}
					})
				})
			})

			ui.Show(func() bool {
				return len(a.snap.Get().Logs) > 0
			}, func() {
				ui.ScrollView().Style(
					s.Width(s.Fill),
					s.MaxHeight(260),
					s.Radius(12),
					s.Background(colorCardBg),
					s.BorderWidth(1),
					s.BorderColor(colorHairline),
				).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(4)).Children(func() {
						ui.For(func() []keyedLogEntry {
							logs := a.snap.Get().Logs
							out := make([]keyedLogEntry, len(logs))
							seen := make(map[string]int, len(logs))
							// Display newest entries first so latest BLE/audio/settings events are immediately visible.
							for i := 0; i < len(logs); i++ {
								e := logs[len(logs)-1-i]
								base := fmt.Sprintf("%d-%s-%s", e.Timestamp.UnixNano(), e.Category, e.Message)
								seen[base]++
								out[i] = keyedLogEntry{
									Key:   fmt.Sprintf("%s#%d", base, seen[base]),
									Entry: e,
								}
							}
							return out
						}, func(row keyedLogEntry) string {
							return row.Key
						}, func(row keyedLogEntry) {
							e := row.Entry
							ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.Padding(4, 6)).Children(func() {
								ui.Text(e.Timestamp.Local().Format("15:04:05")).Style(stMonoMuted, s.NoShrink(true))
								ui.Text(strings.ToUpper(e.Level)).Style(logLevelPillStyle(e.Level), s.NoShrink(true))
								ui.Text(e.Category).Style(stPillMuted, s.Font("Menlo"), s.NoShrink(true))
								ui.Text(e.Message).Style(s.FontSize(12), s.TextColor(s.Palette.Text), s.Grow(1), s.MinWidth(0))
							})
						})
					})
				})
			}, func() {
				ui.Column().Style(stCard, s.Padding(16), s.Align(s.Center)).Children(func() {
					ui.Text(a.t("No Logs", "暂无日志")).Style(stMutedText)
				})
			})
		})

		// Borderless quiet Credits footer directly on canvas
		ui.Row().Style(s.Width(s.Fill), s.Padding(2, 4), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Wrap(true), s.Gap(8)).Children(func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				kIcon(kubaiHeart, 12, colorMiOrange)
				ui.Text(a.t("Credits", "致谢")).Style(stSmallMuted, s.FontWeight(s.Semibold))
			})

			ui.Row().Style(s.Gap(4), s.Align(s.Center), s.Wrap(true)).Children(func() {
				a.creditLinkGhost(c, "Kubai Icons", "https://icons.kubai.design")
				ui.Text("·").Style(stSmallMuted)
				a.creditLinkGhost(c, "mygo.run", "https://mygo.run")
				ui.Text("·").Style(stSmallMuted)
				a.creditLinkGhost(c, "HD838A/remote-mic-app", "https://github.com/HD838A/remote-mic-app")
			})
		})
	})
}

func formatVersionPill(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	v = strings.TrimPrefix(strings.TrimPrefix(v, "v"), "V")
	if v == "" {
		return ""
	}
	return "v" + v
}

func (a *App) softwareUpdateRow() {
	canToggleAuto := a.updates != nil && a.updates.SetAutomaticChecks != nil
	canCheck := a.updates != nil && a.updates.CheckForUpdates != nil

	ui.Row().Style(s.Width(s.Fill), s.Padding(11, 14), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Wrap(true), s.Gap(10)).Children(func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
			kIcon(kubaiRotateCw, 15, s.Palette.TextMuted)
			ui.Text(a.t("Software Update", "软件更新")).Style(s.FontSize(13), s.FontWeight(s.Medium))

			ui.Show(func() bool {
				return formatVersionPill(a.updateState.Get().Version) != ""
			}, func() {
				ui.Text(func() string {
					return formatVersionPill(a.updateState.Get().Version)
				}).Style(stPillMuted, s.Font("Menlo"))
			})

			ui.Show(func() bool {
				st := a.updateState.Get()
				return formatVersionPill(st.AvailableVersion) != "" || !st.Enabled || !st.LastCheck.IsZero()
			}, func() {
				ui.Text(func() string {
					st := a.updateState.Get()
					lang := a.lang()
					if ver := formatVersionPill(st.AvailableVersion); ver != "" {
						return tr(lang, ver+" available", "有新版本 "+ver)
					}
					if !st.Enabled {
						return tr(lang, "Dev Build", "开发构建")
					}
					return tr(lang, "Up to Date", "已是最新")
				}).Tooltip(func() string {
					st := a.updateState.Get()
					if st.LastCheck.IsZero() {
						return ""
					}
					ts := st.LastCheck.Local().Format("2006-01-02 15:04")
					return tr(a.lang(), "Last checked: "+ts, "上次检查："+ts)
				}).Style(
					stPillBase,
					s.Background(func() s.Color {
						if formatVersionPill(a.updateState.Get().AvailableVersion) != "" {
							return colorAccentBg
						}
						return colorMutedBg
					}),
					s.TextColor(func() s.Color {
						if formatVersionPill(a.updateState.Get().AvailableVersion) != "" {
							return colorAccentFg
						}
						return s.Palette.TextMuted
					}),
				)
			})
		})

		ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Text(a.t("Auto", "自动检查")).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
				a.syncedUpdateSwitch(
					a.t("Automatic Update Checks", "自动检查更新"),
					func(st updateState) bool { return st.AutomaticChecks },
					func(on bool) {
						if a.updates != nil && a.updates.SetAutomaticChecks != nil {
							a.updates.SetAutomaticChecks(on)
							a.updateState.Set(a.updates.snapshot())
						}
					},
				).Disabled(!canToggleAuto)
			})

			ui.ButtonBase().
				Label(a.t("Check for Updates", "检查更新")).
				Style(stActionChipBtn).
				Disabled(!canCheck).
				OnClick(func() {
					if a.updates != nil && a.updates.CheckForUpdates != nil {
						a.updates.CheckForUpdates()
					}
				}).
				Children(func() {
					kIcon(kubaiDownload, 13, s.Palette.TextMuted)
					ui.Text(a.t("Check", "检查更新")).Style(s.FontSize(12), s.FontWeight(s.Medium))
				})
		})
	})
}

func (a *App) hardwareDiagnosticsRow(c *ui.Context) {
	// Always reset holdTalkActive if the remote leaves PhaseReady while held.
	ui.Watch(func() bridge.LifecyclePhase {
		return a.snap.Get().Phase
	}, func(p, _ bridge.LifecyclePhase) {
		if p != bridge.PhaseReady && a.holdTalkActive.Peek() {
			a.holdTalkActive.Set(false)
		}
	})

	ui.Column().Style(s.Width(s.Fill), s.Padding(11, 14), s.Gap(12)).Children(func() {
		ui.ButtonBase().
			Label(a.t("Hardware & Audio Diagnostics", "硬件与音频调试")).
			Style(
				s.Width(s.Fill),
				s.Align(s.Center),
				s.Justify(s.SpaceBetween),
				s.Gap(8),
				s.Cursor(s.CursorPointer),
			).
			OnClick(func() {
				a.connAdvancedExpanded.Set(!a.connAdvancedExpanded.Peek())
			}).
			Children(func() {
				ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
					kIcon(kubaiWrench, 15, s.Palette.TextMuted)
					ui.Text(a.t("Hardware & Audio Diagnostics", "硬件与音频调试")).Style(s.FontSize(13), s.FontWeight(s.Medium))
				})
				kReactiveIcon(func() *ui.SVG {
					if a.connAdvancedExpanded.Get() {
						return kubaiChevronUp
					}
					return kubaiChevronDown
				}, 14, func() s.Color { return s.Palette.TextMuted })
			})

		ui.Show(func() bool {
			return a.connAdvancedExpanded.Get()
		}, func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
				ui.Divider()

				// Technical telemetry: ATVV Capabilities + Last Stop Reason (clean flat columns, no nested cards)
				ui.Box().Style(s.Width(s.Fill), s.Columns(s.Repeat(2, s.Fr(1))), s.Gap(12)).Children(func() {
					a.telemetryTile(
						a.t("ATVV Audio Codec", "ATVV 语音能力"),
						func() string {
							dev := a.snap.Get().ConnectedDevice
							if dev == nil {
								return "16 kHz IMA-ADPCM • 120B"
							}
							rate := dev.Capabilities.SampleRate
							if rate <= 0 {
								rate = atvv.SampleRate16k
							}
							frame := dev.Capabilities.FrameSize
							if frame <= 0 {
								frame = atvv.DefaultFrameSize
							}
							return fmt.Sprintf("%d kHz IMA-ADPCM • %dB", rate/1000, frame)
						},
					)
					a.telemetryTile(
						a.t("Last Stop Reason", "上次停止原因"),
						func() string {
							return formatStopReason(a.lang(), a.snap.Get().LastStopReason)
						},
					)
				})

				// Audio Engine Stats inline bar
				ui.Row().Style(s.Width(s.Fill), s.Padding(4, 0), s.Justify(s.SpaceBetween), s.Align(s.Center), s.Wrap(true)).Children(func() {
					ui.Text(func() string {
						st := a.snap.Get().AudioStats
						lang := a.lang()
						state := tr(lang, "Stopped", "已停止")
						if st.Running {
							state = tr(lang, "Running", "运行中")
						}
						return fmt.Sprintf("%s: %s", tr(lang, "Engine", "音频引擎"), state)
					}).Style(stMonoMuted)

					ui.Text(func() string {
						st := a.snap.Get().AudioStats
						return fmt.Sprintf("%s: %d  •  %s: %d",
							tr(a.lang(), "Samples", "已写采样"), st.WrittenSamples,
							tr(a.lang(), "Clipped", "削波采样"), st.ClippedSamples,
						)
					}).Style(stMonoMuted)
				})

				// Debug voice triggers: Hold to Talk, Open/Close Mic, Play 440 Hz Test Tone
				ui.Row().Style(stWrapRow).Children(func() {
					ui.ButtonBase().
						Style(
							stChip,
							s.Padding(6, 12),
							s.When(func() bool {
								return a.holdTalkActive.Get() || a.snap.Get().VoiceStreaming
							}, s.Of(s.Background(colorMiOrange), s.BorderColor(colorMiOrange), s.TextColor(s.Hex("#FFFFFF")))),
						).
						Disabled(func() bool {
							return a.snap.Get().Phase != bridge.PhaseReady
						}).
						OnPointer(func(ev ui.PointerEvent) {
							switch ev.Kind {
							case ui.PointerPress:
								if a.ctrl == nil || a.snap.Peek().Phase != bridge.PhaseReady {
									return
								}
								a.holdTalkActive.Set(true)
								if err := a.ctrl.RequestMicOpen(); err != nil {
									a.holdTalkActive.Set(false)
									c.Toast(err.Error())
								}
							case ui.PointerRelease, ui.PointerCancel:
								wasActive := a.holdTalkActive.Peek()
								if wasActive {
									a.holdTalkActive.Set(false)
								}
								if wasActive && a.ctrl != nil && a.snap.Peek().Phase == bridge.PhaseReady {
									_ = a.ctrl.RequestMicClose()
								}
							}
						}).
						Children(func() {
							ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
								kDynIcon(kubaiMic, 13, func() s.Color {
									if a.holdTalkActive.Get() || a.snap.Get().VoiceStreaming {
										return s.Hex("#FFFFFF")
									}
									return s.Palette.Text
								})
								ui.Text(a.t("Hold to Talk", "按住说话")).Style(s.FontSize(12.5), s.FontWeight(s.Semibold))
							})
						})

					ui.ButtonBase().
						Label(func() string {
							lang := a.lang()
							if a.snap.Get().VoiceStreaming {
								return tr(lang, "Close Mic", "关闭麦克风")
							}
							return tr(lang, "Open Mic", "打开麦克风")
						}).
						Style(stActionChipBtn).
						Disabled(func() bool {
							return a.snap.Get().Phase != bridge.PhaseReady
						}).
						OnClick(func() {
							if a.ctrl == nil {
								return
							}
							if a.snap.Peek().VoiceStreaming {
								if err := a.ctrl.RequestMicClose(); err != nil {
									c.Toast(err.Error())
								}
							} else {
								if err := a.ctrl.RequestMicOpen(); err != nil {
									c.Toast(err.Error())
								}
							}
						}).
						Children(func() {
							kReactiveIcon(func() *ui.SVG {
								if a.snap.Get().VoiceStreaming {
									return kubaiMicOff
								}
								return kubaiMic
							}, 13, func() s.Color { return s.Palette.TextMuted })
							ui.Text(func() string {
								lang := a.lang()
								if a.snap.Get().VoiceStreaming {
									return tr(lang, "Close Mic", "关闭麦克风")
								}
								return tr(lang, "Open Mic", "打开麦克风")
							}).Style(s.FontSize(12.5), s.FontWeight(s.Medium))
						})

					ui.ButtonBase().
						Label(a.t("Play 440 Hz Test Tone", "播放 440 Hz 测试音")).
						Style(stActionChipBtn).
						Disabled(func() bool {
							snap := a.snap.Get()
							return snap.VoiceStreaming || snap.Settings.OutputDeviceUID == ""
						}).
						OnClick(func() {
							if a.ctrl == nil {
								return
							}
							if err := a.ctrl.PlayTestTone(); err != nil {
								c.Toast(err.Error())
							} else {
								c.Toast(tr(a.langPeek(), "Played 440 Hz test tone", "已播放 440 Hz 测试音"))
							}
						}).
						Children(func() {
							kIcon(kubaiVolume2, 13, s.Palette.TextMuted)
							ui.Text(a.t("Play 440 Hz Test Tone", "440 Hz 测试音")).Style(s.FontSize(12.5), s.FontWeight(s.Medium))
						})
				})
			})
		})
	})
}

func (a *App) creditLinkGhost(c *ui.Context, label, url string) {
	ui.ButtonBase().
		Label(label).
		Tooltip(url).
		Style(stLinkGhost).
		OnClick(func() {
			c.OpenURL(url)
		}).
		Children(func() {
			ui.Text(label).Style(s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted))
			kIcon(kubaiArrowUpRight, 11, s.Palette.TextMuted)
		})
}

func (a *App) permissionRow(
	c *ui.Context,
	titleEN, titleZH, pane string,
	statusFn func(bridge.Snapshot) string,
) {
	ui.Row().Style(s.Width(s.Fill), s.Padding(11, 14), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
			kReactiveIcon(func() *ui.SVG {
				if isPermissionGranted(statusFn(a.snap.Get())) {
					return kubaiCircleCheck
				}
				return kubaiTriangleAlert
			}, 15, func() s.Color {
				switch strings.ToLower(strings.TrimSpace(statusFn(a.snap.Get()))) {
				case "granted":
					return colorSuccessFg
				case "denied", "restricted":
					return colorDangerFg
				case "not_determined":
					return colorWarnFg
				default:
					return s.Palette.TextMuted
				}
			})

			ui.Text(a.t(titleEN, titleZH)).Style(s.FontSize(13), s.FontWeight(s.Medium))
			ui.Text(func() string {
				return formatPermission(a.lang(), statusFn(a.snap.Get()))
			}).Style(
				stPillBase,
				s.Background(func() s.Color {
					switch strings.ToLower(strings.TrimSpace(statusFn(a.snap.Get()))) {
					case "granted":
						return colorSuccessBg
					case "denied", "restricted":
						return colorDangerBg
					case "not_determined":
						return colorWarnBg
					default:
						return colorMutedBg
					}
				}),
				s.TextColor(func() s.Color {
					switch strings.ToLower(strings.TrimSpace(statusFn(a.snap.Get()))) {
					case "granted":
						return colorSuccessFg
					case "denied", "restricted":
						return colorDangerFg
					case "not_determined":
						return colorWarnFg
					default:
						return s.Palette.TextMuted
					}
				}),
			)
		})

		iconActionButton(kubaiExternalLink, 14, s.Palette.TextMuted, a.t("Open Settings", "打开设置"), func() {
			if a.ctrl != nil {
				if err := a.ctrl.OpenSystemSettings(pane); err != nil {
					c.Toast(err.Error())
				}
			}
		})
	})
}

func (a *App) langChoiceChip(code, labelEN, labelZH string) {
	active := func() bool {
		return a.snap.Get().Settings.Language == code
	}
	ui.ButtonBase().
		Style(stChip, s.When(active, stChipActive)).
		OnClick(func() {
			if a.ctrl != nil {
				a.ctrl.UpdateSettings(func(cfg *store.Settings) {
					cfg.Language = code
				})
			}
		}).
		Children(func() {
			ui.Text(a.t(labelEN, labelZH)).Style(s.FontSize(12))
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

func logLevelPillStyle(level string) s.Attr {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "error":
		return stPillDanger
	case "warn":
		return stPillWarn
	default:
		return stPillAccent
	}
}
