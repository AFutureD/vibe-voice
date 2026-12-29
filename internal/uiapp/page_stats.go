package uiapp

import (
	"fmt"
	"sort"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"xiaomi-remote/internal/atvv"
	"xiaomi-remote/internal/store"
)

type rankedItem struct {
	Key   string
	Label string
	Count int
	Ratio float32 // 0..100
}

func (a *App) pageStats(c *ui.Context) {
	ui.Column().Style(stPageContainer).Children(func() {
		a.pageHeader(
			"Statistics",
			"使用统计",
			nil,
		)

		// 4 Clean Single-Layer Metric Tiles directly on canvas
		ui.Box().Style(stFourColGrid).Children(func() {
			a.metricCard(
				kubaiGamepad,
				a.t("Total Button Presses", "总按键次数"),
				func() string { return fmt.Sprintf("%d", a.snap.Get().Stats.TotalPresses) },
				colorAccentFg,
			)
			a.metricCard(
				kubaiClock,
				a.t("Total Voice Time", "总语音时长"),
				func() string { return formatDuration(a.snap.Get().Stats.TotalVoiceSeconds) },
				colorMiOrange,
			)
			a.metricCard(
				kubaiActivity,
				a.t("This Week Presses", "本周按键数"),
				func() string { return fmt.Sprintf("%d", a.snap.Get().Stats.WeeklyPresses) },
				colorSuccessFg,
			)
			a.metricCard(
				kubaiTimer,
				a.t("Longest Voice Session", "最长单次语音"),
				func() string { return formatDuration(a.snap.Get().Stats.LongestSessionSec) },
				colorWarnFg,
			)
		})

		// Two-column lower section: Canvas section headers -> ONE clean surface each
		ui.Box().Style(stTwoColGrid).Children(func() {
			// Left column: Top Pressed Buttons + Top Used Actions
			ui.Column().Style(s.Width(s.Fill), s.Gap(20)).Children(func() {
				a.rankedBarSection(
					a.t("Top Pressed Buttons", "高频按键"),
					a.t("No Data", "暂无数据"),
					func() []rankedItem {
						snap := a.snap.Get()
						lang := a.lang()
						items := make([]rankedItem, 0, len(snap.Stats.ButtonCounts))
						maxVal := 0
						for btn, cnt := range snap.Stats.ButtonCounts {
							if cnt <= 0 {
								continue
							}
							if cnt > maxVal {
								maxVal = cnt
							}
							items = append(items, rankedItem{
								Key:   string(btn),
								Label: formatButtonName(lang, btn),
								Count: cnt,
							})
						}
						return finalizeRanked(items, maxVal, 6)
					},
					colorMiOrange,
				)

				a.rankedBarSection(
					a.t("Top Used Actions", "高频动作"),
					a.t("No Data", "暂无数据"),
					func() []rankedItem {
						snap := a.snap.Get()
						lang := a.lang()
						items := make([]rankedItem, 0, len(snap.Stats.ActionCounts))
						maxVal := 0
						for act, cnt := range snap.Stats.ActionCounts {
							if cnt <= 0 {
								continue
							}
							if cnt > maxVal {
								maxVal = cnt
							}
							items = append(items, rankedItem{
								Key:   act,
								Label: fmt.Sprintf("%s  %s", formatPresetBadge(act), formatPresetLabel(lang, act)),
								Count: cnt,
							})
						}
						return finalizeRanked(items, maxVal, 6)
					},
					colorAccentFg,
				)
			})

			// Right column: 12-week Activity Heatmap + Top Longest Voice Sessions
			ui.Column().Style(s.Width(s.Fill), s.Gap(20)).Children(func() {
				a.heatmapSection(c)
				a.topVoiceSessionsSection()
			})
		})
	})
}

func (a *App) metricCard(icon *ui.SVG, label func() string, value func() string, accent s.Color) {
	ui.Column().Style(stCard, s.Padding(14), s.Gap(6)).Children(func() {
		ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
			kIcon(icon, 13, accent)
			ui.Text(label).Style(stSmallMuted)
		})
		ui.Text(value).Style(stMetricValue, s.TextColor(accent))
	})
}

func (a *App) rankedBarSection(
	title func() string,
	emptyText func() string,
	itemsFn func() []rankedItem,
	barColor s.Color,
) {
	ui.Column().Style(stSection).Children(func() {
		ui.Text(title).Style(stCanvasSectionTitle, s.Padding(0, 2))
		ui.Column().Style(stCard, s.Padding(14, 16), s.Gap(10)).Children(func() {
			ui.Show(func() bool {
				return len(itemsFn()) > 0
			}, func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
					ui.For(func() []string {
						items := itemsFn()
						keys := make([]string, len(items))
						for i, it := range items {
							keys[i] = it.Key
						}
						return keys
					}, func(k string) string {
						return k
					}, func(k string) {
						lookup := func() rankedItem {
							for _, it := range itemsFn() {
								if it.Key == k {
									return it
								}
							}
							return rankedItem{Key: k}
						}
						ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
							ui.Row().Style(s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Align(s.Center)).Children(func() {
								ui.Text(func() string { return lookup().Label }).Style(s.FontSize(12.5), s.FontWeight(s.Medium))
								ui.Text(func() string { return fmt.Sprintf("%d", lookup().Count) }).Style(stMonoMuted)
							})
							ui.Box().Style(s.Width(s.Fill), s.Height(7), s.Radius(999), s.Background(colorMutedBg)).Children(func() {
								ui.Box().Style(
									s.Width(func() s.Length { return s.Percent(lookup().Ratio) }),
									s.Height(7),
									s.Radius(999),
									s.Background(barColor),
								)
							})
						})
					})
				})
			}, func() {
				ui.Text(emptyText).Style(stMutedText)
			})
		})
	})
}

func (a *App) heatmapSection(c *ui.Context) {
	ui.Column().Style(stSection).Children(func() {
		ui.Row().Style(stSectionHeaderRow).Children(func() {
			ui.Text(a.t("Activity Heatmap", "近 12 周热力图")).Style(stCanvasSectionTitle, s.Grow(1), s.MinWidth(0))
			ui.Row().Style(s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Text(a.t("Less", "少")).Style(stSmallMuted)
				for _, col := range []s.Color{colorHeat0, colorHeat1, colorHeat2, colorHeat3, colorHeat4} {
					ui.Box().Style(s.Width(10), s.Height(10), s.Radius(2), s.Background(col))
				}
				ui.Text(a.t("More", "多")).Style(stSmallMuted)
			})
		})

		// Single clean surface holding the 12-week x 7-day heatmap directly (ZERO inner card!)
		var heatEl ui.Element
		ui.Box().Ref(&heatEl).
			Style(
				s.Width(s.Fill),
				s.Height(144),
				s.Radius(12),
				s.Background(colorCardBg),
				s.BorderWidth(1),
				s.BorderColor(colorHairline),
			).
			Draw(func(p *ui.Painter, r ui.Rect) {
				daily := a.snap.Peek().Stats.DailyCounts
				today := c.Now()

				const (
					weeks = 12
					days  = 7
					gap   = float32(4)
					pad   = float32(14)
				)
				availW := max(float32(1), r.W-pad*2-gap*float32(weeks-1))
				availH := max(float32(1), r.H-pad*2-gap*float32(days-1))
				cellSize := min(availW/float32(weeks), availH/float32(days))
				if cellSize < 4 {
					cellSize = 4
				}

				gridW := float32(weeks)*cellSize + float32(weeks-1)*gap
				gridH := float32(days)*cellSize + float32(days-1)*gap
				startX := r.X + (r.W-gridW)/2
				startY := r.Y + (r.H-gridH)/2

				// Find max daily count in the 84-day window for relative shading.
				maxCnt := 0
				counts := make([]int, weeks*days)
				for idx := 0; idx < weeks*days; idx++ {
					daysAgo := (weeks*days - 1) - idx
					key := today.AddDate(0, 0, -daysAgo).Format("2006-01-02")
					cnt := daily[key]
					counts[idx] = cnt
					if cnt > maxCnt {
						maxCnt = cnt
					}
				}

				for w := 0; w < weeks; w++ {
					for d := 0; d < days; d++ {
						idx := w*days + d
						cnt := counts[idx]
						col := heatmapColor(cnt, maxCnt)
						x := startX + float32(w)*(cellSize+gap)
						y := startY + float32(d)*(cellSize+gap)
						p.Fill(ui.Rect{X: x, Y: y, W: cellSize, H: cellSize}, col, 3)
					}
				}
			})

		type heatmapKey struct {
			totalPresses int
			totalVoiceMs int64
			dailyDays    int
		}
		ui.Watch(func() heatmapKey {
			st := a.snap.Get().Stats
			return heatmapKey{
				totalPresses: st.TotalPresses,
				totalVoiceMs: int64(st.TotalVoiceSeconds * 1000),
				dailyDays:    len(st.DailyCounts),
			}
		}, func(_, _ heatmapKey) {
			heatEl.Repaint()
		})
	})
}

func (a *App) topVoiceSessionsSection() {
	ui.Column().Style(stSection).Children(func() {
		ui.Text(a.t("Top Longest Voice Sessions", "最长语音会话")).Style(stCanvasSectionTitle, s.Padding(0, 2))

		ui.Show(func() bool {
			return len(a.snap.Get().Stats.TopVoiceSessions) > 0
		}, func() {
			// Single hairline-divided surface directly on canvas (ZERO inner cards!)
			ui.Column().Style(stSurfaceGroup).Children(func() {
				ui.For(func() []store.VoiceSessionRecord {
					return a.snap.Get().Stats.TopVoiceSessions
				}, func(rec store.VoiceSessionRecord) string {
					if rec.ID != "" {
						return rec.ID
					}
					return rec.StartedAt.Format("20060102150405.000")
				}, func(rec store.VoiceSessionRecord) {
					ui.Row().Style(
						s.Width(s.Fill),
						s.Padding(10, 14),
						s.Justify(s.SpaceBetween),
						s.Align(s.Center),
						s.Gap(8),
						s.BorderWidth(0, 0, 1, 0),
						s.BorderColor(colorDivider),
					).Children(func() {
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
							ui.Text(rec.StartedAt.Local().Format("2006-01-02 15:04:05")).Style(stMonoText)
							ui.Text(func() string {
								name := rec.RemoteName
								if name == "" {
									name = tr(a.lang(), "Xiaomi Remote", "小米遥控器")
								}
								return fmt.Sprintf("%s • %s", name, formatStopReason(a.lang(), rec.StopReason))
							}).Style(stSmallMuted)
						})
						ui.Text(formatDuration(rec.DurationSec)).Style(stPillOrange, s.Font("Menlo"))
					})
				})
			})
		}, func() {
			ui.Column().Style(stCard, s.Padding(14, 16)).Children(func() {
				ui.Text(a.t("No Data", "暂无数据")).Style(stMutedText)
			})
		})
	})
}

func finalizeRanked(items []rankedItem, maxVal, limit int) []rankedItem {
	sort.Slice(items, func(i, j int) bool {
		if items[i].Count != items[j].Count {
			return items[i].Count > items[j].Count
		}
		return items[i].Key < items[j].Key
	})
	if len(items) > limit {
		items = items[:limit]
	}
	for i := range items {
		if maxVal > 0 {
			pct := float32(items[i].Count) * 100 / float32(maxVal)
			if pct < 8 {
				pct = 8
			}
			items[i].Ratio = pct
		}
	}
	return items
}

func heatmapColor(count, maxCnt int) s.Color {
	if count <= 0 || maxCnt <= 0 {
		return colorHeat0
	}
	ratio := float64(count) / float64(maxCnt)
	switch {
	case ratio >= 0.75:
		return colorHeat4
	case ratio >= 0.50:
		return colorHeat3
	case ratio >= 0.25:
		return colorHeat2
	default:
		return colorHeat1
	}
}

// Ensure atvv import stays used cleanly if needed in future stats helpers.
var _ = atvv.ButtonOK
