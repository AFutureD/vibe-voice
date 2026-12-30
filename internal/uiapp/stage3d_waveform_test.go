package uiapp_test

import (
	"errors"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/native"
	"github.com/egoist/mygo/ui"

	"xiaomi-remote/internal/atvv"
	"xiaomi-remote/internal/bridge"
	"xiaomi-remote/internal/store"
	"xiaomi-remote/internal/uiapp"
	"xiaomi-remote/modules/stage3d"
)

// fakeStage3D records Attach, Render, HitTest, and Close calls without requiring Metal.
type fakeStage3D struct {
	mu          sync.Mutex
	attachedTex *native.Texture
	renders     []stage3d.RenderParams
	hitResult   stage3d.HitResult
	hitQueries  [][2]float64
	closedCount int
}

func (f *fakeStage3D) Attach(tex *native.Texture) error {
	f.mu.Lock()
	f.attachedTex = tex
	f.mu.Unlock()
	return nil
}

func (f *fakeStage3D) Render(params stage3d.RenderParams) error {
	f.mu.Lock()
	cp := params
	cp.Buttons = append([]stage3d.ButtonVisual(nil), params.Buttons...)
	f.renders = append(f.renders, cp)
	f.mu.Unlock()
	return nil
}

func (f *fakeStage3D) HitTest(nx, ny float64) stage3d.HitResult {
	f.mu.Lock()
	f.hitQueries = append(f.hitQueries, [2]float64{nx, ny})
	res := f.hitResult
	f.mu.Unlock()
	return res
}

func (f *fakeStage3D) Close() error {
	f.mu.Lock()
	f.closedCount++
	f.mu.Unlock()
	return nil
}

func (f *fakeStage3D) renderCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.renders)
}

func (f *fakeStage3D) lastRender() stage3d.RenderParams {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.renders) == 0 {
		return stage3d.RenderParams{}
	}
	return f.renders[len(f.renders)-1]
}

func TestStage3DControllerPhysicsInertiaResetAndHitTest(t *testing.T) {
	fs := &fakeStage3D{
		hitResult: stage3d.HitResult{Button: "ok", OnBody: true},
	}
	ctrl := uiapp.NewStage3DController(func() (stage3d.Stage, error) {
		return fs, nil
	})
	t.Cleanup(func() { _ = ctrl.Close() })

	t0 := time.Date(2026, 12, 29, 16, 0, 0, 0, time.UTC)
	ctrl.SetViewport(800, 600)

	idlePaired := uiapp.StageInput{
		Connected: true,
		WidthPx:   1600,
		HeightPx:  1200,
	}

	// 1. First paired resting frame renders once with calm green LED and settles to 0%-idle!
	nativeOK, active := ctrl.RenderFrame(t0, idlePaired)
	if !nativeOK {
		t.Fatalf("expected nativeOK=true with fake stage3d")
	}
	if active {
		t.Fatalf("expected stillActive=false when paired and resting (0%% idle CPU)")
	}
	if fs.renderCount() != 1 {
		t.Fatalf("expected 1 initial render, got %d", fs.renderCount())
	}
	if fs.attachedTex == nil {
		t.Fatalf("expected native.Texture attached")
	}
	first := fs.lastRender()
	if first.Camera.YawRad != 0 || first.Camera.PitchRad != 0 || first.Camera.RollRad != 0 || first.Camera.Zoom != 1.0 {
		t.Fatalf("expected straight upright initial camera pose (0, 0, 0, 1.0), got %+v", first.Camera)
	}

	// Subsequent frame with identical state must skip Render completely (0%-idle).
	_, active2 := ctrl.RenderFrame(t0.Add(16*time.Millisecond), idlePaired)
	if active2 || fs.renderCount() != 1 {
		t.Fatalf("expected zero redundant renders while resting: active=%v count=%d", active2, fs.renderCount())
	}

	// 2. Unpaired pairing guidance pulses Home + Menu + LED in Xiaomi Orange 0xFF6900.
	unpaired := uiapp.StageInput{
		Connected:    false,
		PairingGuide: true,
		WidthPx:      1600,
		HeightPx:     1200,
	}
	_, activeUnpaired := ctrl.RenderFrame(t0.Add(50*time.Millisecond), unpaired)
	if !activeUnpaired {
		t.Fatalf("expected unpaired pairing guidance to keep subtle pulse active when ReduceMotion=false")
	}
	unpairedParams := fs.lastRender()
	if unpairedParams.Camera.YawRad != 0 || unpairedParams.Camera.PitchRad != 0 || unpairedParams.Camera.RollRad != 0 || unpairedParams.Camera.Zoom != 1.0 {
		t.Fatalf("expected straight upright unpaired camera pose (0, 0, 0, 1.0), got %+v", unpairedParams.Camera)
	}
	foundHome, foundMenu, foundLED := false, false, false
	for _, b := range unpairedParams.Buttons {
		if b.Name == "home" && b.GlowHexRGB == 0xFF6900 && b.Glow > 0 {
			foundHome = true
		}
		if b.Name == "menu" && b.GlowHexRGB == 0xFF6900 && b.Glow > 0 {
			foundMenu = true
		}
		if b.Name == "led" && b.GlowHexRGB == 0xFF6900 && b.Glow > 0 {
			foundLED = true
		}
	}
	if !foundHome || !foundMenu || !foundLED {
		t.Fatalf("expected home+menu+led Xiaomi Orange pairing visuals, got %+v", unpairedParams.Buttons)
	}

	// ReduceMotion honors 0%-idle even during pairing guidance.
	unpairedRM := unpaired
	unpairedRM.ReduceMotion = true
	_, activeRM := ctrl.RenderFrame(t0.Add(100*time.Millisecond), unpairedRM)
	if activeRM {
		t.Fatalf("expected stillActive=false under ReduceMotion")
	}

	// 3. Pointer drag orbit -> updates yaw & pitch, then release coasts with exponential inertia until settled!
	tDrag := t0.Add(200 * time.Millisecond)
	ctrl.BeginDrag(400, 300, 1, tDrag)
	ctrl.UpdateDrag(520, 260, tDrag.Add(20*time.Millisecond))
	yawAfterDrag, pitchAfterDrag, _ := ctrl.Pose()
	if yawAfterDrag == uiapp.StageDefaultYaw || pitchAfterDrag == uiapp.StageDefaultPitch {
		t.Fatalf("expected drag to rotate camera, got yaw=%v pitch=%v", yawAfterDrag, pitchAfterDrag)
	}
	ctrl.EndDrag(520, 260, false, tDrag.Add(25*time.Millisecond))

	// Step through inertia frames; must coast further and eventually settle cleanly to active=false.
	coasted := false
	settled := false
	curT := tDrag.Add(41 * time.Millisecond)
	for i := 0; i < 180; i++ {
		_, still := ctrl.RenderFrame(curT, idlePaired)
		yNow, _, _ := ctrl.Pose()
		if math.Abs(yNow-yawAfterDrag) > 0.01 {
			coasted = true
		}
		if !still {
			settled = true
			break
		}
		curT = curT.Add(16 * time.Millisecond)
	}
	if !coasted || !settled {
		t.Fatalf("expected drag inertia to coast and settle cleanly: coasted=%v settled=%v", coasted, settled)
	}

	// 4. Scroll & pinch zoom clamp strictly within [0.75, 1.75] and settle.
	for i := 0; i < 20; i++ {
		ctrl.ApplyZoomDelta(-120)
	}
	ctrl.ApplyPinchScale(2.5)
	for i := 0; i < 120; i++ {
		curT = curT.Add(16 * time.Millisecond)
		_, still := ctrl.RenderFrame(curT, idlePaired)
		if !still {
			break
		}
	}
	_, _, zHi := ctrl.Pose()
	if zHi < 1.70 || zHi > 1.75+1e-6 {
		t.Fatalf("expected clamped max zoom <= 1.75, got %v", zHi)
	}

	// 5. Double-click triggers smooth spring back to straight upright pose (0, 0, 0, 1.0) and settles to 0%-idle.
	if !ctrl.BeginDrag(400, 300, 2, curT) {
		t.Fatalf("expected double-click BeginDrag to return true")
	}
	resetSettled := false
	for i := 0; i < 180; i++ {
		curT = curT.Add(16 * time.Millisecond)
		_, still := ctrl.RenderFrame(curT, idlePaired)
		if !still {
			resetSettled = true
			break
		}
	}
	if !resetSettled {
		t.Fatalf("expected double-click spring reset to settle cleanly")
	}
	yRes, pRes, zRes := ctrl.Pose()
	resCam := fs.lastRender().Camera
	if yRes != 0 || pRes != 0 || zRes != 1.0 || resCam.YawRad != 0 || resCam.PitchRad != 0 || resCam.RollRad != 0 || resCam.Zoom != 1.0 {
		t.Fatalf("expected exact straight upright reset pose (0, 0, 0, 1.0), got pose=(%v, %v, %v) cam=%+v",
			yRes, pRes, zRes, resCam)
	}

	// 6. Hardware digital-twin rule: pointer hover & single clicks on the 3D stage NEVER highlight,
	// depress, or HitTest any button (only real hardware ActiveButtons / VoiceActive / PairingGuide do).
	rendersBeforeClick := fs.renderCount()
	// Hover movement without drag is ignored.
	if ctrl.UpdateDrag(405, 305, curT.Add(10*time.Millisecond)) {
		t.Fatalf("expected pointer hover without drag to return false")
	}
	// Short single click (< 5 DIP travel) triggers ZERO HitTest, ZERO button highlight/depression, and stays 0%-idle!
	ctrl.BeginDrag(400, 300, 1, curT.Add(20*time.Millisecond))
	ctrl.EndDrag(402, 301, false, curT.Add(40*time.Millisecond))
	_, afterClickActive := ctrl.RenderFrame(curT.Add(80*time.Millisecond), idlePaired)
	if afterClickActive {
		t.Fatalf("expected pointer click on 3D stage to remain 0%%-idle (no click bounce)")
	}
	if fs.renderCount() != rendersBeforeClick {
		t.Fatalf("expected zero extra GPU renders on stationary click: before=%d after=%d", rendersBeforeClick, fs.renderCount())
	}
	fs.mu.Lock()
	hitCount := len(fs.hitQueries)
	fs.mu.Unlock()
	if hitCount != 0 {
		t.Fatalf("expected zero HitTest calls from pointer click/hover, got %d", hitCount)
	}
	for _, b := range fs.lastRender().Buttons {
		if b.Name != "led" && (b.Pressed > 0 || b.Glow > 0) {
			t.Fatalf("expected zero button highlight/depression after in-app click, got %+v", fs.lastRender().Buttons)
		}
	}

	// 6b. Real-time physical ActiveButtons depress + smooth release decay back to 0%-idle.
	pressedInput := idlePaired
	pressedInput.ActiveButtons = map[atvv.RemoteButton]bool{atvv.ButtonVolUp: true}
	_, _ = ctrl.RenderFrame(curT.Add(400*time.Millisecond), pressedInput)
	foundVolUp := false
	for _, b := range fs.lastRender().Buttons {
		if b.Name == "vol_up" && b.Pressed >= 0.99 && b.Glow > 0.8 {
			foundVolUp = true
		}
	}
	if !foundVolUp {
		t.Fatalf("expected physical ButtonVolUp to depress+glow 'vol_up', got %+v", fs.lastRender().Buttons)
	}
	// Release physical button -> decays smoothly and settles back to 0%-idle.
	relSettled := false
	relT := curT.Add(416 * time.Millisecond)
	for i := 0; i < 60; i++ {
		_, still := ctrl.RenderFrame(relT, idlePaired)
		if !still {
			relSettled = true
			break
		}
		relT = relT.Add(16 * time.Millisecond)
	}
	if !relSettled {
		t.Fatalf("expected released physical button decay to settle to 0%%-idle")
	}

	// 6c. Real voice streaming drives Btn_Voice + Bottom_LED visuals.
	voiceInput := idlePaired
	voiceInput.VoiceActive = true
	voiceInput.VoiceLevel = 0.65
	_, voiceStillActive := ctrl.RenderFrame(relT.Add(20*time.Millisecond), voiceInput)
	if !voiceStillActive {
		t.Fatalf("expected VoiceActive to drive active Btn_Voice breathing glow")
	}
	foundVoiceBtn, foundVoiceLED := false, false
	for _, b := range fs.lastRender().Buttons {
		if b.Name == "voice" && b.Pressed > 0.5 && b.Glow > 0.4 {
			foundVoiceBtn = true
		}
		if b.Name == "led" && b.Glow > 0.5 && b.GlowHexRGB == 0xFF3B30 {
			foundVoiceLED = true
		}
	}
	if !foundVoiceBtn || !foundVoiceLED {
		t.Fatalf("expected real VoiceActive to drive Btn_Voice and Bottom_LED, got %+v", fs.lastRender().Buttons)
	}

	// 7. Close is idempotent and closes underlying stage once.
	if err := ctrl.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := ctrl.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	fs.mu.Lock()
	closedCount := fs.closedCount
	fs.mu.Unlock()
	if closedCount != 1 {
		t.Fatalf("expected underlying stage Close called once, got %d", closedCount)
	}
}

func TestStage3DControllerPitchClampAndShortestPathReset(t *testing.T) {
	const maxPitch = math.Pi / 4 // ±45°
	const radPerDIP = 0.0085

	if uiapp.StageDefaultYaw != 0 || uiapp.StageDefaultPitch != 0 || uiapp.StageDefaultRoll != 0 || uiapp.StageDefaultZoom != 1.0 {
		t.Fatalf("expected straight upright defaults (0,0,0,1.0), got (%v,%v,%v,%v)",
			uiapp.StageDefaultYaw, uiapp.StageDefaultPitch, uiapp.StageDefaultRoll, uiapp.StageDefaultZoom)
	}

	fs := &fakeStage3D{}
	ctrl := uiapp.NewStage3DController(func() (stage3d.Stage, error) { return fs, nil })
	t.Cleanup(func() { _ = ctrl.Close() })

	t0 := time.Date(2026, 12, 29, 16, 30, 0, 0, time.UTC)
	paired := uiapp.StageInput{Connected: true, WidthPx: 1200, HeightPx: 900}
	unpaired := uiapp.StageInput{PairingGuide: true, WidthPx: 1200, HeightPx: 900}

	// Default upright pose for both unpaired and paired.
	ctrl.RenderFrame(t0, unpaired)
	cam := fs.lastRender().Camera
	if cam.YawRad != 0 || cam.PitchRad != 0 || cam.RollRad != 0 || cam.Zoom != 1.0 {
		t.Fatalf("expected upright default in unpaired mode, got %+v", cam)
	}
	ctrl.RenderFrame(t0.Add(16*time.Millisecond), paired)
	cam = fs.lastRender().Camera
	if cam.YawRad != 0 || cam.PitchRad != 0 || cam.RollRad != 0 || cam.Zoom != 1.0 {
		t.Fatalf("expected upright default in paired mode, got %+v", cam)
	}

	// Extreme positive vertical drag + fling inertia must strictly clamp pitch to +math.Pi/4 (+45°).
	curT := t0.Add(50 * time.Millisecond)
	ctrl.BeginDrag(400, 300, 1, curT)
	ctrl.UpdateDrag(400, 5300, curT.Add(16*time.Millisecond)) // +5000 DIP -> +42.5 rad raw
	_, pitchHi, _ := ctrl.Pose()
	if math.Abs(pitchHi-maxPitch) > 1e-9 {
		t.Fatalf("expected positive drag pitch clamped to +pi/4 (%v), got %v", maxPitch, pitchHi)
	}
	ctrl.EndDrag(400, 5300, false, curT.Add(20*time.Millisecond))
	for i := 0; i < 60; i++ {
		curT = curT.Add(16 * time.Millisecond)
		ctrl.RenderFrame(curT, paired)
		_, p, _ := ctrl.Pose()
		if p > maxPitch+1e-12 || p < -maxPitch-1e-12 {
			t.Fatalf("inertia exceeded ±pi/4 pitch clamp: %v", p)
		}
		if rPitch := fs.lastRender().Camera.PitchRad; rPitch > maxPitch+1e-12 || rPitch < -maxPitch-1e-12 {
			t.Fatalf("rendered Camera.PitchRad exceeded ±pi/4: %v", rPitch)
		}
	}

	// Extreme negative vertical drag + fling inertia must strictly clamp pitch to -math.Pi/4 (-45°).
	ctrl.BeginDrag(400, 300, 1, curT)
	ctrl.UpdateDrag(400, -9700, curT.Add(16*time.Millisecond)) // -10000 DIP -> -85 rad raw
	_, pitchLo, _ := ctrl.Pose()
	if math.Abs(pitchLo-(-maxPitch)) > 1e-9 {
		t.Fatalf("expected negative drag pitch clamped to -pi/4 (%v), got %v", -maxPitch, pitchLo)
	}
	ctrl.EndDrag(400, -9700, false, curT.Add(20*time.Millisecond))
	for i := 0; i < 60; i++ {
		curT = curT.Add(16 * time.Millisecond)
		ctrl.RenderFrame(curT, paired)
		_, p, _ := ctrl.Pose()
		if p > maxPitch+1e-12 || p < -maxPitch-1e-12 {
			t.Fatalf("negative inertia exceeded ±pi/4 pitch clamp: %v", p)
		}
	}

	// Double-click shortest-path reset from multi-turn yaw = 2*pi + 0.3 (and pitched + zoomed).
	ctrl.TriggerReset()
	curT = curT.Add(16 * time.Millisecond)
	rmPaired := paired
	rmPaired.ReduceMotion = true
	ctrl.RenderFrame(curT, rmPaired)
	if y, p, z := ctrl.Pose(); y != 0 || p != 0 || z != 1.0 {
		t.Fatalf("expected ReduceMotion reset to exact (0,0,1.0), got (%v,%v,%v)", y, p, z)
	}

	// Spin > 360° horizontally to yaw = 2*math.Pi + 0.3, plus pitch and zoom.
	targetYaw := 2*math.Pi + 0.3
	dx := float32(targetYaw / radPerDIP)
	curT = curT.Add(100 * time.Millisecond)
	ctrl.BeginDrag(0, 0, 1, curT)
	ctrl.UpdateDrag(dx, 60, curT.Add(20*time.Millisecond))
	ctrl.EndDrag(dx, 60, true, curT.Add(25*time.Millisecond)) // canceled=true -> zero inertia, hold exact pose
	ctrl.ApplyPinchScale(1.4)
	curT = curT.Add(16 * time.Millisecond)
	ctrl.RenderFrame(curT, paired)

	yawBeforeReset, pitchBeforeReset, _ := ctrl.Pose()
	if math.Abs(yawBeforeReset-targetYaw) > 1e-3 {
		t.Fatalf("expected unrestricted 360°+ yaw ~%v before reset, got %v", targetYaw, yawBeforeReset)
	}
	if pitchBeforeReset <= 0 || pitchBeforeReset > maxPitch {
		t.Fatalf("expected valid pitch before reset, got %v", pitchBeforeReset)
	}

	// Trigger double-click reset: yaw must immediately normalize to +0.3 in [-pi, pi] and spring smoothly to 0.
	curT = curT.Add(16 * time.Millisecond)
	if !ctrl.BeginDrag(100, 100, 2, curT) {
		t.Fatalf("expected double-click reset to return true")
	}
	yawAfterNorm, _, _ := ctrl.Pose()
	if yawAfterNorm < -math.Pi || yawAfterNorm > math.Pi {
		t.Fatalf("expected normalized yaw in [-pi, pi], got %v", yawAfterNorm)
	}
	if math.Abs(yawAfterNorm-0.3) > 1e-3 {
		t.Fatalf("expected yaw normalized from 2*pi+0.3 to ~0.3, got %v", yawAfterNorm)
	}

	totalYawTravel := 0.0
	prevYaw := yawAfterNorm
	settled := false
	for i := 0; i < 180; i++ {
		curT = curT.Add(16 * time.Millisecond)
		_, still := ctrl.RenderFrame(curT, paired)
		yNow, pNow, _ := ctrl.Pose()
		totalYawTravel += math.Abs(yNow - prevYaw)
		if yNow < -1e-6 || yNow > prevYaw+1e-6 {
			t.Fatalf("expected monotonic shortest-path yaw reset from +0.3 to 0, prev=%v now=%v", prevYaw, yNow)
		}
		if math.Abs(pNow) > maxPitch+1e-12 {
			t.Fatalf("pitch exceeded ±pi/4 during reset: %v", pNow)
		}
		prevYaw = yNow
		if !still {
			settled = true
			break
		}
	}
	if !settled {
		t.Fatalf("expected double-click reset from 2*pi+0.3 to settle")
	}
	if totalYawTravel > 0.35 {
		t.Fatalf("expected shortest-path angular travel ~0.3 rad (no 2*pi unwind), got %v", totalYawTravel)
	}
	finalCam := fs.lastRender().Camera
	if finalCam.YawRad != 0 || finalCam.PitchRad != 0 || finalCam.RollRad != 0 || finalCam.Zoom != 1.0 {
		t.Fatalf("expected exact straight upright camera (0,0,0,1.0) after reset, got %+v", finalCam)
	}

	// Also verify shortest-path reset from yaw = 2*math.Pi - 0.3 (normalizes to -0.3 and springs +0.3 to 0).
	negTargetYaw := 2*math.Pi - 0.3
	dx2 := float32(negTargetYaw / radPerDIP)
	curT = curT.Add(100 * time.Millisecond)
	ctrl.BeginDrag(0, 0, 1, curT)
	ctrl.UpdateDrag(dx2, -40, curT.Add(20*time.Millisecond))
	ctrl.EndDrag(dx2, -40, true, curT.Add(25*time.Millisecond))
	curT = curT.Add(16 * time.Millisecond)
	if !ctrl.BeginDrag(100, 100, 2, curT) {
		t.Fatalf("expected second double-click reset to return true")
	}
	yawAfterNorm2, _, _ := ctrl.Pose()
	if math.Abs(yawAfterNorm2-(-0.3)) > 1e-3 {
		t.Fatalf("expected yaw normalized from 2*pi-0.3 to ~-0.3, got %v", yawAfterNorm2)
	}
	totalYawTravel2 := 0.0
	prevYaw2 := yawAfterNorm2
	settled2 := false
	for i := 0; i < 180; i++ {
		curT = curT.Add(16 * time.Millisecond)
		_, still := ctrl.RenderFrame(curT, paired)
		yNow, _, _ := ctrl.Pose()
		totalYawTravel2 += math.Abs(yNow - prevYaw2)
		prevYaw2 = yNow
		if !still {
			settled2 = true
			break
		}
	}
	if !settled2 || totalYawTravel2 > 0.35 {
		t.Fatalf("expected shortest-path reset from 2*pi-0.3: settled=%v travel=%v", settled2, totalYawTravel2)
	}
	finalCam2 := fs.lastRender().Camera
	if finalCam2.YawRad != 0 || finalCam2.PitchRad != 0 || finalCam2.RollRad != 0 || finalCam2.Zoom != 1.0 {
		t.Fatalf("expected exact upright camera after second reset, got %+v", finalCam2)
	}
}

func TestHomeStageZeroButtonsAndStatesWithFakeAndNilStage3D(t *testing.T) {
	for _, mode := range []string{"fake_stage3d", "nil_fallback", "error_fallback"} {
		t.Run(mode, func(t *testing.T) {
			st, err := store.Open(t.TempDir())
			if err != nil {
				t.Fatalf("store.Open: %v", err)
			}
			bleMgr := newFakeBLEManager()
			devID := "22222222-3333-4444-5555-666666666666"
			bleMgr.devices[devID] = newFakeRC003Device(devID, "Xiaomi Bluetooth Remote", 64)
			host := newFakeHost()
			ctrl := bridge.NewController(bleMgr, host, st, bridge.Options{PermissionPollInterval: -1})
			ctrl.Start()
			t.Cleanup(ctrl.Close)

			var fs *fakeStage3D
			app := uiapp.New(ctrl, "")
			switch mode {
			case "fake_stage3d":
				fs = &fakeStage3D{hitResult: stage3d.HitResult{Button: "home", OnBody: true}}
				app.SetStage3DFactory(func() (stage3d.Stage, error) { return fs, nil })
			case "error_fallback":
				app.SetStage3DFactory(func() (stage3d.Stage, error) { return nil, errors.ErrUnsupported })
			}

			tt := ui.NewTester(app.View, 1060, 760)
			t.Cleanup(tt.Close)
			tt.SetLocale("en-US")
			tt.Frame()

			countButtons := func() int {
				n := 0
				for _, acc := range tt.AccessAll() {
					if acc.Role == ui.RoleButton {
						n++
					}
				}
				return n
			}

			// State 1: Unpaired Home stage -> ZERO buttons on Home (only 7 sidebar buttons: top status card + 6 nav items).
			if got := countButtons(); got != 7 {
				t.Fatalf("[%s] unpaired Home: expected 7 sidebar-only buttons, got %d", mode, got)
			}
			if !tt.HasText("Hold Home + Menu for 3s to pair") {
				t.Fatalf("[%s] expected unpaired pairing guidance on Home, texts=%q", mode, tt.Texts())
			}
			assertReactiveClean(t, tt)

			// State 2: Connect remote -> Paired 3D Home stage -> pure 3D showcase (ZERO buttons, ZERO nameplate, ZERO bottom caption)!
			ctrl.Connect(devID)
			waitForText(t, tt, "Connected", 2*time.Second)
			waitForText(t, tt, "64%", 2*time.Second)
			if got := countButtons(); got != 7 {
				t.Fatalf("[%s] paired Home: expected 7 sidebar-only buttons, got %d", mode, got)
			}
			if tt.HasText("RC003") || tt.HasText("Xiaomi Bluetooth Remote") || tt.HasText("Drag to orbit") || tt.HasText("Hold Home + Menu for 3s to pair") {
				t.Fatalf("[%s] expected pure Paired Home stage without nameplate or caption, texts=%q", mode, tt.Texts())
			}

			// Clicking/hovering the 3D stage canvas must NOT highlight any button or show a click pill.
			stageCenter := ui.Point{X: 635, Y: 380}
			tt.MoveTo(stageCenter)
			tt.Press(stageCenter, 0)
			tt.Release(stageCenter)
			tt.Frame()
			if fs != nil {
				fs.mu.Lock()
				hitCount := len(fs.hitQueries)
				fs.mu.Unlock()
				if hitCount != 0 {
					t.Fatalf("[%s] expected zero HitTest calls on Home canvas click, got %d", mode, hitCount)
				}
				for _, b := range fs.lastRender().Buttons {
					if b.Name != "led" && (b.Pressed > 0 || b.Glow > 0) {
						t.Fatalf("[%s] expected zero button highlight on Home canvas click, got %+v", mode, fs.lastRender().Buttons)
					}
				}
			}
			assertReactiveClean(t, tt)

			// State 3: Real voice-active Home stage -> ZERO bottom waveform card, full 3D stage height preserved,
			// ZERO buttons on Home, and 3D remote Btn_Voice + Bottom_LED stay highlighted!
			var idleStageHeightPx int
			if fs != nil {
				idleStageHeightPx = fs.lastRender().HeightPx
			}
			if err := ctrl.RequestMicOpen(); err != nil {
				t.Fatalf("[%s] RequestMicOpen: %v", mode, err)
			}
			waitForText(t, tt, "Streaming ", 2*time.Second)
			if tt.HasText("Voice Recording") || tt.HasText("Voice · 60s Limit") || tt.HasText("60s Limit Approaching") {
				t.Fatalf("[%s] expected no bottom voice waveform dock on Home while voice is active, texts=%q", mode, tt.Texts())
			}
			if got := countButtons(); got != 7 {
				t.Fatalf("[%s] voice-active Home: expected 7 sidebar-only buttons, got %d", mode, got)
			}
			if fs != nil {
				last := fs.lastRender()
				if last.HeightPx != idleStageHeightPx {
					t.Fatalf("expected 3D stage to keep full height while voice active: idle=%d active=%d", idleStageHeightPx, last.HeightPx)
				}
				foundVoice := false
				for _, b := range last.Buttons {
					if b.Name == "voice" && b.Pressed > 0.5 && b.Glow > 0.3 {
						foundVoice = true
					}
				}
				if !foundVoice {
					t.Fatalf("expected Btn_Voice glow+depress on 3D stage while voice active, got %+v", last.Buttons)
				}
			}
			if err := ctrl.RequestMicClose(); err != nil {
				t.Fatalf("[%s] RequestMicClose: %v", mode, err)
			}
			waitForText(t, tt, "Idle", 2*time.Second)

			assertReactiveClean(t, tt)
		})
	}
}
