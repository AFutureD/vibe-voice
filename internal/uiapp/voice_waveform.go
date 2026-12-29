package uiapp

import (
	"fmt"
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"xiaomi-remote/internal/bridge"
)

const (
	waveBarWidthDIP   float32 = 2.0
	waveBarGapDIP     float32 = 2.0
	waveBarPitchDIP   float32 = waveBarWidthDIP + waveBarGapDIP // 4.0 DIP
	waveQuietFloorDIP float32 = 2.5
	waveLeftFadeDIP   float32 = 36.0
	waveBarsPerSec    float64 = 1000.0 / float64(bridge.WaveformBarPeriodMs) // 33.3333 bars/sec
	waveHardwareLimit float64 = 60.0
)

type cachedTickLabel struct {
	sec    int
	valid  bool
	layout *ui.TextLayout
}

type waveformViewState struct {
	visualHead    float64
	lastFrameTime time.Time
	lastSeq       uint64
	lastStreaming bool
	tickCache     [8]cachedTickLabel
	tickCursor    int
	lastTimerTxt  string
	lastTimerLay  *ui.TextLayout
}

var (
	stWaveTickText = s.Of(
		s.FontSize(9.5),
		s.FontWeight(s.Medium),
		s.FontFeatures("tnum"),
	)
	stWaveTimerText = s.Of(
		s.FontSize(13),
		s.FontWeight(s.Semibold),
		s.FontFeatures("tnum"),
	)
)

// simulatedWaveformTelemetry generates a realistic speech-like Apple Voice Memos
// waveform stream when the diagnostic preview toggle is enabled.
func simulatedWaveformTelemetry(now, startedAt time.Time) bridge.WaveformTelemetry {
	if startedAt.IsZero() {
		startedAt = now
	}
	elapsed := now.Sub(startedAt).Seconds()
	if elapsed < 0 {
		elapsed = 0
	}
	// Wrap preview smoothly every 59s so it never stalls if left on during QA.
	elapsed = math.Mod(elapsed, 59.0)
	seq := uint64(elapsed*waveBarsPerSec) + 1
	count := int(min(seq, uint64(bridge.WaveformBars)))

	var wt bridge.WaveformTelemetry
	wt.Streaming = true
	wt.StartedAt = now.Add(-time.Duration(elapsed * float64(time.Second)))
	wt.LastBarAt = now
	wt.DurationSec = elapsed
	wt.Seq = seq
	wt.BarCount = count
	if elapsed >= 57.0 {
		wt.Warning = "critical"
	} else if elapsed >= 53.0 {
		wt.Warning = "warning"
	}

	// Synthesize natural vocal phrase cadence (syllables + micro-pauses).
	for age := 0; age < count; age++ {
		barSeq := int64(seq) - int64(age)
		t := float64(barSeq) / waveBarsPerSec
		// Phrase envelope (1.6s cadence with brief pauses).
		phrase := 0.5 + 0.5*math.Sin(t*2.1)
		if phrase < 0.22 {
			wt.Bars[bridge.WaveformBars-1-age] = 0.02
			continue
		}
		syllable := 0.5 + 0.5*math.Sin(t*14.5+math.Sin(t*3.7)*1.8)
		harmonic := 0.5 + 0.5*math.Cos(t*23.0)
		amp := (0.18 + 0.62*syllable + 0.20*harmonic) * ((phrase - 0.22) / 0.78)
		amp = clampFloat64(amp, 0.03, 0.96)
		wt.Bars[bridge.WaveformBars-1-age] = float32(amp)
	}
	latest := wt.Bars[bridge.WaveformBars-1]
	wt.RMS = latest * 0.45
	wt.Peak = latest * 0.75
	wt.LevelDB = float32(-52.0 + float64(latest)*48.0)
	return wt
}

func (a *App) readWaveformTelemetry(now time.Time) bridge.WaveformTelemetry {
	if a.previewVoiceWaveform.Peek() {
		return simulatedWaveformTelemetry(now, a.previewVoiceStarted)
	}
	if a.ctrl != nil {
		return a.ctrl.WaveformTelemetry()
	}
	// Fallback for headless tests with nil ctrl.
	snap := a.snap.Peek()
	var wt bridge.WaveformTelemetry
	wt.Streaming = snap.VoiceStreaming
	wt.StartedAt = snap.VoiceStartedAt
	wt.DurationSec = snap.VoiceDurationSec
	wt.Warning = snap.VoiceWarning
	wt.RMS = snap.VoiceRMS
	wt.Peak = snap.VoicePeak
	wt.LevelDB = snap.VoiceDB
	wt.Seq = snap.WaveformSeq
	n := min(len(snap.Waveform), bridge.WaveformBars)
	if n > 0 {
		copy(wt.Bars[bridge.WaveformBars-n:], snap.Waveform[len(snap.Waveform)-n:])
	}
	if wt.Seq > 0 {
		wt.BarCount = int(min(wt.Seq, uint64(bridge.WaveformBars)))
	} else {
		// Derive bar count if a synthetic test populated Waveform without WaveformSeq.
		for i := 0; i < bridge.WaveformBars; i++ {
			if wt.Bars[i] > 0 {
				wt.BarCount = bridge.WaveformBars - i
				wt.Seq = uint64(wt.BarCount)
				break
			}
		}
	}
	return wt
}

func (st *waveformViewState) tickLayout(p *ui.Painter, sec int) *ui.TextLayout {
	for i := range st.tickCache {
		if st.tickCache[i].valid && st.tickCache[i].sec == sec && st.tickCache[i].layout != nil {
			return st.tickCache[i].layout
		}
	}
	m := sec / 60
	rem := sec % 60
	label := fmt.Sprintf("%d:%02d", m, rem)
	lay := p.ShapeText(label, stWaveTickText, 64)
	slot := st.tickCursor % len(st.tickCache)
	st.tickCache[slot] = cachedTickLabel{sec: sec, valid: true, layout: lay}
	st.tickCursor++
	return lay
}

func formatTabularTimer(sec float64) string {
	if sec < 0 {
		sec = 0
	}
	totalTenths := int(math.Floor(sec*10.0 + 1e-6))
	tenths := totalTenths % 10
	totalSec := totalTenths / 10
	mins := totalSec / 60
	secs := totalSec % 60
	return fmt.Sprintf("%02d:%02d.%d", mins, secs, tenths)
}

func smoothstep32(edge0, edge1, x float32) float32 {
	if edge1 <= edge0 {
		return 1
	}
	t := (x - edge0) / (edge1 - edge0)
	if t <= 0 {
		return 0
	}
	if t >= 1 {
		return 1
	}
	return t * t * (3 - 2*t)
}

func (st *waveformViewState) advance(now time.Time, wt bridge.WaveformTelemetry, reduceMotion bool) {
	if !wt.Streaming || reduceMotion {
		st.visualHead = float64(wt.Seq)
		st.lastSeq = wt.Seq
		st.lastStreaming = wt.Streaming
		st.lastFrameTime = now
		return
	}

	dt := now.Sub(st.lastFrameTime).Seconds()
	if st.lastFrameTime.IsZero() || dt <= 0 || dt > 0.1 {
		dt = 1.0 / 60.0
	}
	st.lastFrameTime = now

	if wt.Seq < st.lastSeq || (!st.lastStreaming && wt.Streaming) {
		st.visualHead = max(0.0, float64(wt.Seq)-1.0)
	}
	st.lastSeq = wt.Seq
	st.lastStreaming = wt.Streaming

	// Lag newest finalized bar by 1.0 bar (30ms) so bars emerging from behind the playhead
	// always already carry real audio data (zero lookahead gaps).
	desired := max(0.0, float64(wt.Seq)-1.0)
	err := desired - st.visualHead
	if err > 8.0 || err < -1.0 {
		st.visualHead = desired
	} else if wt.Seq > 0 {
		vel := waveBarsPerSec + err*6.0
		vel = clampFloat64(vel, 0.0, waveBarsPerSec*2.2)
		st.visualHead += vel * dt
		if st.visualHead > float64(wt.Seq) {
			st.visualHead = float64(wt.Seq)
		}
	}
}

func (st *waveformViewState) paintStage(p *ui.Painter, r ui.Rect, wt bridge.WaveformTelemetry, compact bool) {
	if r.W < 24 || r.H < 24 {
		return
	}
	now := p.Now()
	reduceMotion := p.ReduceMotion()
	st.advance(now, wt, reduceMotion)

	// CRITICAL 0%-IDLE CPU GATE:
	// Request 60fps ONLY while actively streaming and Reduce Motion is off.
	// When silent/idle, we request zero animation frames -> 0.0% idle CPU & GPU!
	if wt.Streaming && !reduceMotion {
		p.AnimationFrameRate(60)
	}

	radius := float32(12)
	rulerH := float32(20)
	playheadFrac := float32(0.72)
	if compact {
		radius = 10
		rulerH = 18
		playheadFrac = 0.70
	}
	if r.W < 360 {
		playheadFrac = 0.62
	}

	rulerRect := ui.Rect{X: r.X, Y: r.Y, W: r.W, H: rulerH}
	plotRect := ui.Rect{X: r.X, Y: r.Y + rulerH + 1, W: r.W, H: max(float32(16), r.H-rulerH-1)}
	playheadX := plotRect.X + plotRect.W*playheadFrac
	midY := plotRect.Y + plotRect.H/2

	// Clipped rounded studio stage.
	p.Clip(r, radius, func() {
		// 1. Background surfaces: stage + subtle top ruler strip + 1 DIP divider.
		p.Fill(r, colorWaveStageBg, 0)
		p.Fill(rulerRect, colorWaveRulerBg, 0)
		p.Fill(ui.Rect{X: r.X, Y: r.Y + rulerH, W: r.W, H: 1}, colorWaveRulerLine, 0)

		// Critical >=57s subtle breathing wash.
		if wt.Streaming && wt.Warning == "critical" {
			alpha := float32(0.07)
			if !reduceMotion {
				pulse := 0.5 + 0.5*math.Sin(float64(now.UnixNano())*1e-9*2*math.Pi*2.0)
				alpha = float32(0.04 + 0.06*pulse)
			}
			p.Fill(plotRect, colorWaveCritBar.Alpha(alpha), 0)
		}

		// 2. Scrolling Time Ruler locked 1:1 to st.visualHead.
		headSec := st.visualHead / waveBarsPerSec
		pxPerSec := float32(waveBarsPerSec) * waveBarPitchDIP
		minSec := headSec - float64(playheadX-plotRect.X)/float64(pxPerSec) - 0.5
		maxSec := headSec + float64(plotRect.X+plotRect.W-playheadX)/float64(pxPerSec) + 0.5
		if minSec < 0 {
			minSec = 0
		}

		startQ := int(math.Floor(minSec * 4.0))
		endQ := int(math.Ceil(maxSec * 4.0))
		for q := startQ; q <= endQ; q++ {
			if q < 0 {
				continue
			}
			tSec := float64(q) * 0.25
			tx := playheadX + float32(tSec-headSec)*pxPerSec
			if tx < rulerRect.X-4 || tx > rulerRect.X+rulerRect.W+4 {
				continue
			}
			aheadAlpha := float32(1.0)
			if tx > playheadX {
				aheadAlpha = 0.38
			}
			fadeAlpha := smoothstep32(0, waveLeftFadeDIP, tx-rulerRect.X)
			alphaMul := aheadAlpha * fadeAlpha
			if alphaMul <= 0.02 {
				continue
			}

			if q%4 == 0 {
				// Major 1.0s tick + cached tabular label.
				tickH := float32(7.0)
				p.Fill(ui.Rect{X: tx, Y: rulerRect.Y + rulerH - tickH, W: 1.0, H: tickH}, colorWaveTickMajor.Alpha(alphaMul), 0)
				lay := st.tickLayout(p, q/4)
				if lay != nil && tx+3+lay.Width < rulerRect.X+rulerRect.W {
					p.Text(lay, tx+3.5, rulerRect.Y+2.5, colorWaveTickMajor.Alpha(alphaMul))
				}
			} else {
				// Minor 0.25s tick.
				tickH := float32(3.5)
				p.Fill(ui.Rect{X: tx, Y: rulerRect.Y + rulerH - tickH, W: 1.0, H: tickH}, colorWaveTickMinor.Alpha(alphaMul), 0)
			}
		}

		// 3. Approaching 01:00 ATVV hardware limit line on the right runway (visible past ~53s).
		if wt.Streaming && headSec >= 50.0 {
			limitX := playheadX + float32(waveHardwareLimit-headSec)*pxPerSec
			if limitX >= plotRect.X && limitX <= plotRect.X+plotRect.W {
				limCol := colorWaveWarnBar
				if wt.Warning == "critical" || headSec >= 57.0 {
					limCol = colorWaveCritBar
				}
				p.Fill(ui.Rect{X: limitX - 0.75, Y: rulerRect.Y, W: 1.5, H: r.H}, limCol.Alpha(0.75), 0)
			}
		}

		// 4. Center horizontal baseline (softer behind recorded bars, crisper on right runway).
		p.Fill(ui.Rect{X: plotRect.X, Y: midY - 0.5, W: max(float32(0), playheadX-plotRect.X), H: 1}, colorWaveAxisBehind, 0)
		p.Fill(ui.Rect{X: playheadX, Y: midY - 0.5, W: max(float32(0), plotRect.X+plotRect.W-playheadX), H: 1}, colorWaveAxisAhead, 0)

		// 5. Mirrored 2.0 DIP pill bars (2.0 DIP gap, 2.5 DIP quiet floor dot, 36 DIP left fade).
		maxBarH := max(float32(12), plotRect.H-12.0)

		activeBarCol := colorWaveRecBar
		floorBarCol := colorWaveRecFloor
		playheadCol := colorWavePlayheadLive
		switch wt.Warning {
		case "critical":
			activeBarCol = colorWaveCritBar
			floorBarCol = colorWaveCritBar.Alpha(0.42)
			playheadCol = colorWaveCritBar
		case "warning":
			activeBarCol = colorWaveWarnBar
			floorBarCol = colorWaveWarnBar.Alpha(0.42)
			playheadCol = colorWaveWarnBar
		}
		if !wt.Streaming {
			activeBarCol = colorWaveFrozenBar
			floorBarCol = colorWaveDormantDot
			if wt.BarCount > 0 {
				playheadCol = colorWavePlayheadIdle
			} else {
				playheadCol = colorWavePlayheadIdle.Alpha(0.55)
			}
		}

		if wt.BarCount > 0 && wt.Seq > 0 {
			limit := min(wt.BarCount, bridge.WaveformBars)
			for age := 0; age < limit; age++ {
				barSeq := int64(wt.Seq) - int64(age)
				if barSeq <= 0 {
					break
				}
				x := playheadX - float32(st.visualHead-float64(barSeq))*waveBarPitchDIP
				if x > playheadX+waveBarWidthDIP {
					continue
				}
				if x < plotRect.X-waveBarWidthDIP {
					break
				}

				amp := wt.Bars[bridge.WaveformBars-1-age]
				if amp < 0 {
					amp = 0
				} else if amp > 1 {
					amp = 1
				}

				// Smooth emergence from beneath the playhead needle over 1.5 bar pitches.
				emerge := smoothstep32(0, waveBarPitchDIP*1.5, playheadX-x)
				// Smooth 36 DIP left-edge alpha fade.
				leftFade := smoothstep32(0, waveLeftFadeDIP, x-plotRect.X)
				alpha := emerge * leftFade
				if alpha <= 0.01 {
					continue
				}

				h := waveQuietFloorDIP + amp*emerge*(maxBarH-waveQuietFloorDIP)
				col := activeBarCol
				if amp < 0.04 {
					col = floorBarCol
				}
				p.Fill(
					ui.Rect{X: x - waveBarWidthDIP/2, Y: midY - h/2, W: waveBarWidthDIP, H: h},
					col.Alpha(alpha),
					waveBarWidthDIP/2,
				)
			}
		} else {
			// Pristine dormant track floor dots along the left side so the stage never looks broken.
			for x := playheadX - waveBarPitchDIP; x >= plotRect.X+4; x -= waveBarPitchDIP {
				leftFade := smoothstep32(0, waveLeftFadeDIP, x-plotRect.X)
				if leftFade <= 0.02 {
					break
				}
				p.Fill(
					ui.Rect{X: x - waveBarWidthDIP/2, Y: midY - waveQuietFloorDIP/2, W: waveBarWidthDIP, H: waveQuietFloorDIP},
					colorWaveDormantDot.Alpha(leftFade),
					waveBarWidthDIP/2,
				)
			}
		}

		// 6. Playhead needle (subtle halo while streaming + 1.5 DIP shaft + 6 DIP top & 4 DIP bottom caps).
		if wt.Streaming {
			haloAlpha := float32(0.08)
			if wt.Warning == "critical" && !reduceMotion {
				pulse := 0.5 + 0.5*math.Sin(float64(now.UnixNano())*1e-9*2*math.Pi*2.0)
				haloAlpha = float32(0.08 + 0.07*pulse)
			}
			p.Fill(ui.Rect{X: playheadX - 3.5, Y: plotRect.Y, W: 7.0, H: plotRect.H}, playheadCol.Alpha(haloAlpha), 0)
		}
		// Subtle ruler guide extension (35% alpha).
		p.Fill(ui.Rect{X: playheadX - 0.5, Y: rulerRect.Y + 3, W: 1.0, H: rulerH - 3}, playheadCol.Alpha(0.35), 0)
		// Main crisp vertical playhead shaft.
		p.Fill(ui.Rect{X: playheadX - 0.75, Y: plotRect.Y, W: 1.5, H: max(float32(4), plotRect.H-3)}, playheadCol, 0)
		// Signature 6.0 DIP circular top cap resting on the ruler divider.
		p.Fill(ui.Rect{X: playheadX - 3.0, Y: plotRect.Y - 3.0, W: 6.0, H: 6.0}, playheadCol, 3.0)
		// 4.0 DIP bottom anchor cap.
		p.Fill(ui.Rect{X: playheadX - 2.0, Y: plotRect.Y + plotRect.H - 4.0, W: 4.0, H: 4.0}, playheadCol, 2.0)
	})

	// Crisp 1 DIP outer border tinted by warning state.
	borderCol := colorHairline
	if wt.Streaming {
		switch wt.Warning {
		case "critical":
			borderCol = colorWaveCritBar.Alpha(0.55)
		case "warning":
			borderCol = colorWaveWarnBar.Alpha(0.45)
		}
	}
	p.Border(r, borderCol, 1, radius)
}

func (a *App) waveformElapsedSec(now time.Time, wt bridge.WaveformTelemetry) float64 {
	if wt.Streaming && !wt.StartedAt.IsZero() {
		if d := now.Sub(wt.StartedAt).Seconds(); d >= 0 && d < 3600 {
			return d
		}
	}
	return wt.DurationSec
}

// voiceWaveformMonitor renders the full Apple Voice Memos waveform header + scrolling studio stage.
// Used in PageVoice (standard 92 DIP) and PageSettings Diagnostics (compact 76 DIP).
func (a *App) voiceWaveformMonitor(compact bool) {
	st := &waveformViewState{}
	stageH := float32(92)
	if compact {
		stageH = 76
	}

	ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		// Compact header: live status dot + tabular elapsed timer + dB readout.
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				// Status dot
				ui.Box().Style(
					s.Width(7), s.Height(7), s.Radius(999), s.NoShrink(true),
					s.Background(func() s.Color {
						snap := a.snap.Get()
						preview := a.previewVoiceWaveform.Get()
						if !snap.VoiceStreaming && !preview {
							return s.Palette.TextMuted.Alpha(0.45)
						}
						switch snap.VoiceWarning {
						case "critical":
							return colorWaveCritBar
						case "warning":
							return colorWaveWarnBar
						default:
							return colorWaveRecBar
						}
					}),
				)

				ui.Text(func() string {
					snap := a.snap.Get()
					preview := a.previewVoiceWaveform.Get()
					lang := a.lang()
					if !snap.VoiceStreaming && !preview {
						return tr(lang, "Idle", "空闲")
					}
					switch snap.VoiceWarning {
					case "critical":
						return tr(lang, "Limit Reached Soon", "即将到达 60 秒上限")
					case "warning":
						return tr(lang, "Approaching 60s Limit", "接近 60 秒上限")
					default:
						return tr(lang, "Recording", "录音中")
					}
				}).Style(
					s.FontSize(12),
					s.FontWeight(s.Semibold),
					s.TextColor(func() s.Color {
						snap := a.snap.Get()
						preview := a.previewVoiceWaveform.Get()
						if !snap.VoiceStreaming && !preview {
							return s.Palette.TextMuted
						}
						switch snap.VoiceWarning {
						case "critical":
							return colorWaveCritBar
						case "warning":
							return colorWaveWarnBar
						default:
							return colorWaveRecBar
						}
					}),
				)
			})

			// Live tabular elapsed timer (00:xx.x / 01:00) + level dB.
			var timerEl ui.Element
			ui.Box().Ref(&timerEl).
				Style(s.Width(170), s.Height(18), s.NoShrink(true)).
				Draw(func(p *ui.Painter, r ui.Rect) {
					now := p.Now()
					wt := a.readWaveformTelemetry(now)
					if wt.Streaming && !p.ReduceMotion() {
						p.AnimationFrameRate(60)
					}
					elapsed := a.waveformElapsedSec(now, wt)
					txt := formatTabularTimer(elapsed)
					if wt.Streaming {
						txt += " / 01:00"
					}
					col := s.Palette.TextMuted
					if wt.Streaming {
						switch wt.Warning {
						case "critical":
							col = colorWaveCritBar
						case "warning":
							col = colorWaveWarnBar
						default:
							col = s.Palette.Text
						}
					}
					if txt != st.lastTimerTxt || st.lastTimerLay == nil {
						st.lastTimerTxt = txt
						st.lastTimerLay = p.ShapeText(txt, stWaveTimerText, r.W)
					}
					if st.lastTimerLay != nil {
						tx := r.X + max(float32(0), r.W-st.lastTimerLay.Width)
						ty := r.Y + max(float32(0), (r.H-st.lastTimerLay.Height)/2)
						p.Text(st.lastTimerLay, tx, ty, col)
					}
				})

			// Targeted wake on voice state changes ONLY (0 idle repaints on unrelated snapshots!).
			type waveWatchKey struct {
				streaming bool
				warning   string
				seq       uint64
				preview   bool
			}
			ui.Watch(func() waveWatchKey {
				snap := a.snap.Get()
				return waveWatchKey{
					streaming: snap.VoiceStreaming,
					warning:   snap.VoiceWarning,
					seq:       snap.WaveformSeq,
					preview:   a.previewVoiceWaveform.Get(),
				}
			}, func(_, _ waveWatchKey) {
				timerEl.Repaint()
			})
		})

		// Scrolling Apple Voice Memos stage canvas.
		var waveEl ui.Element
		ui.Box().Ref(&waveEl).
			Style(s.Width(s.Fill), s.Height(stageH)).
			Draw(func(p *ui.Painter, r ui.Rect) {
				wt := a.readWaveformTelemetry(p.Now())
				st.paintStage(p, r, wt, compact)
			})

		type waveWatchKey struct {
			streaming bool
			warning   string
			seq       uint64
			preview   bool
		}
		ui.Watch(func() waveWatchKey {
			snap := a.snap.Get()
			return waveWatchKey{
				streaming: snap.VoiceStreaming,
				warning:   snap.VoiceWarning,
				seq:       snap.WaveformSeq,
				preview:   a.previewVoiceWaveform.Get(),
			}
		}, func(_, _ waveWatchKey) {
			waveEl.Repaint()
		})
	})
}

// homeVoiceWaveformDock renders the floating minimalist Apple Voice Memos dock
// at the bottom of the 3D Home Stage whenever Voice is triggered — ZERO buttons!
func (a *App) homeVoiceWaveformDock() {
	st := &waveformViewState{}

	ui.Column().Style(
		s.Width(s.Fill),
		s.MaxWidth(640),
		s.Background(colorHomeDockBg),
		s.BorderWidth(1),
		s.BorderColor(colorHairline),
		s.Radius(16),
		s.Padding(12, 14, 14, 14),
		s.Gap(8),
	).Children(func() {
		// Minimalist top status strip: pulsing red dot + "Voice Listening" + live tabular 00:xx.x timer.
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Box().Style(
					s.Width(7), s.Height(7), s.Radius(999), s.NoShrink(true),
					s.Background(func() s.Color {
						switch a.snap.Get().VoiceWarning {
						case "critical":
							return colorWaveCritBar
						case "warning":
							return colorWaveWarnBar
						default:
							return colorWaveRecBar
						}
					}),
				)
				ui.Text(func() string {
					lang := a.lang()
					switch a.snap.Get().VoiceWarning {
					case "critical":
						return tr(lang, "60s Limit Approaching", "即将到达 60 秒上限")
					case "warning":
						return tr(lang, "Voice · 60s Limit", "语音输入 · 接近 60 秒")
					default:
						return tr(lang, "Voice Recording", "语音录音中")
					}
				}).Style(
					s.FontSize(12),
					s.FontWeight(s.Semibold),
					s.TextColor(func() s.Color {
						switch a.snap.Get().VoiceWarning {
						case "critical":
							return colorWaveCritBar
						case "warning":
							return colorWaveWarnBar
						default:
							return colorWaveRecBar
						}
					}),
				)
			})

			var timerEl ui.Element
			ui.Box().Ref(&timerEl).
				Style(s.Width(150), s.Height(18), s.NoShrink(true)).
				Draw(func(p *ui.Painter, r ui.Rect) {
					now := p.Now()
					wt := a.readWaveformTelemetry(now)
					if wt.Streaming && !p.ReduceMotion() {
						p.AnimationFrameRate(60)
					}
					elapsed := a.waveformElapsedSec(now, wt)
					txt := formatTabularTimer(elapsed) + " / 01:00"
					col := s.Palette.Text
					switch wt.Warning {
					case "critical":
						col = colorWaveCritBar
					case "warning":
						col = colorWaveWarnBar
					}
					if txt != st.lastTimerTxt || st.lastTimerLay == nil {
						st.lastTimerTxt = txt
						st.lastTimerLay = p.ShapeText(txt, stWaveTimerText, r.W)
					}
					if st.lastTimerLay != nil {
						tx := r.X + max(float32(0), r.W-st.lastTimerLay.Width)
						ty := r.Y + max(float32(0), (r.H-st.lastTimerLay.Height)/2)
						p.Text(st.lastTimerLay, tx, ty, col)
					}
				})

			type waveWatchKey struct {
				streaming bool
				warning   string
				seq       uint64
				preview   bool
			}
			ui.Watch(func() waveWatchKey {
				snap := a.snap.Get()
				return waveWatchKey{
					streaming: snap.VoiceStreaming,
					warning:   snap.VoiceWarning,
					seq:       snap.WaveformSeq,
					preview:   a.previewVoiceWaveform.Get(),
				}
			}, func(_, _ waveWatchKey) {
				timerEl.Repaint()
			})
		})

		var waveEl ui.Element
		ui.Box().Ref(&waveEl).
			Style(s.Width(s.Fill), s.Height(92)).
			Draw(func(p *ui.Painter, r ui.Rect) {
				wt := a.readWaveformTelemetry(p.Now())
				st.paintStage(p, r, wt, false)
			})

		type waveWatchKey struct {
			streaming bool
			warning   string
			seq       uint64
			preview   bool
		}
		ui.Watch(func() waveWatchKey {
			snap := a.snap.Get()
			return waveWatchKey{
				streaming: snap.VoiceStreaming,
				warning:   snap.VoiceWarning,
				seq:       snap.WaveformSeq,
				preview:   a.previewVoiceWaveform.Get(),
			}
		}, func(_, _ waveWatchKey) {
			waveEl.Repaint()
		})
	})
}
