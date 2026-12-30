package stage3d_test

import (
	"errors"
	"runtime"
	"testing"
	"time"

	"github.com/egoist/mygo/native"

	"xiaomi-remote/modules/stage3d"
)

func TestStageLifecycleRenderAndHitTest(t *testing.T) {
	st, err := stage3d.NewStage()
	if errors.Is(err, errors.ErrUnsupported) && runtime.GOOS != "darwin" {
		t.Skipf("stage3d unsupported on %s", runtime.GOOS)
	}
	if err != nil {
		t.Fatalf("NewStage() failed: %v", err)
	}
	closed := false
	defer func() {
		if !closed {
			if err := st.Close(); err != nil {
				t.Errorf("deferred Close() failed: %v", err)
			}
		}
	}()

	// Render before Attach must fail with ErrNotAttached.
	err = st.Render(stage3d.RenderParams{
		WidthPx:  640,
		HeightPx: 800,
		Camera:   stage3d.CameraState{Zoom: 1.0},
	})
	if !errors.Is(err, stage3d.ErrNotAttached) {
		t.Fatalf("Render before Attach: got %v, want ErrNotAttached", err)
	}

	// HitTest before first Render must return empty result safely.
	if pre := st.HitTest(0.5, 0.5); pre.Button != "" || pre.OnBody {
		t.Fatalf("HitTest before Render: got %+v, want empty", pre)
	}

	tex := native.NewTexture()
	if err := st.Attach(tex); err != nil {
		t.Fatalf("Attach() failed: %v", err)
	}

	// Invalid dimensions must fail with ErrInvalidSize.
	for _, dims := range [][2]int{{0, 800}, {640, 0}, {-10, 800}} {
		err = st.Render(stage3d.RenderParams{
			WidthPx:  dims[0],
			HeightPx: dims[1],
			Camera:   stage3d.CameraState{Zoom: 1.0},
		})
		if !errors.Is(err, stage3d.ErrInvalidSize) {
			t.Fatalf("Render(%dx%d): got %v, want ErrInvalidSize", dims[0], dims[1], err)
		}
	}

	// Render default Hero 3/4 pose at 640x800 with pairing glow on home/menu + physical press.
	heroParams := stage3d.RenderParams{
		WidthPx:  640,
		HeightPx: 800,
		Camera: stage3d.CameraState{
			YawRad:   -0.32,
			PitchRad: 0.24,
			RollRad:  0.0,
			Zoom:     1.0,
			DarkMode: false,
		},
		Buttons: []stage3d.ButtonVisual{
			{Name: "home", Pressed: 1.0, Glow: 0.9, GlowHexRGB: 0xFF6900},
			{Name: "menu", Pressed: 0.4, Glow: 0.9, GlowHexRGB: 0xFF6900},
			{Name: "led", Glow: 0.8, GlowHexRGB: 0x22C55E},
		},
	}
	if err := st.Render(heroParams); err != nil {
		t.Fatalf("Render(hero 640x800) failed: %v", err)
	}

	// Center hit test at Hero 3/4 pose must hit the remote.
	heroHit := st.HitTest(0.5, 0.5)
	t.Logf("Hero 3/4 center HitTest(0.5, 0.5) => %+v", heroHit)
	if !heroHit.OnBody && heroHit.Button == "" {
		t.Fatalf("expected HitTest(0.5, 0.5) to hit remote, got %+v", heroHit)
	}

	// Corner must miss the remote (transparent backdrop).
	cornerHit := st.HitTest(0.02, 0.02)
	if cornerHit.OnBody || cornerHit.Button != "" {
		t.Fatalf("expected corner HitTest(0.02, 0.02) to miss, got %+v", cornerHit)
	}

	// Out-of-bounds coordinates must safely return empty HitResult.
	if oob := st.HitTest(-0.25, 1.5); oob.OnBody || oob.Button != "" {
		t.Fatalf("expected out-of-bounds HitTest to return empty, got %+v", oob)
	}

	// Render straight-on front view in DarkMode with D-Pad + Volume rocker tilts,
	// then verify Y-flip and button hit mapping across the front face.
	frontParams := stage3d.RenderParams{
		WidthPx:  640,
		HeightPx: 800,
		Camera: stage3d.CameraState{
			YawRad:   0,
			PitchRad: 0,
			RollRad:  0,
			Zoom:     1.0,
			DarkMode: true,
		},
		Buttons: []stage3d.ButtonVisual{
			{Name: "up", Pressed: 0.8, Glow: 0.5, GlowHexRGB: 0x38BDF8},
			{Name: "vol_up", Pressed: 0.6, Glow: 0.4, GlowHexRGB: 0xFF6900},
		},
	}
	if err := st.Render(frontParams); err != nil {
		t.Fatalf("Render(front 640x800) failed: %v", err)
	}

	frontCenter := st.HitTest(0.5, 0.5)
	t.Logf("Front center HitTest(0.5, 0.5) => %+v", frontCenter)
	if !frontCenter.OnBody {
		t.Fatalf("expected front center hit on remote, got %+v", frontCenter)
	}

	// Scan front face to verify top-to-bottom Y-flip (D-Pad/OK in upper half, Home/TV/Volume below).
	foundButtons := make(map[string][2]float64)
	for yi := 10; yi <= 90; yi += 2 {
		ny := float64(yi) / 100.0
		for xi := 35; xi <= 65; xi += 2 {
			nx := float64(xi) / 100.0
			h := st.HitTest(nx, ny)
			if h.Button != "" {
				if _, exists := foundButtons[h.Button]; !exists {
					foundButtons[h.Button] = [2]float64{nx, ny}
				}
			}
		}
	}
	t.Logf("Discovered buttons on front scan (%d): %v", len(foundButtons), foundButtons)
	for _, want := range []string{"power", "voice", "ok", "up", "down", "left", "right", "back", "home", "menu", "vol_up", "vol_down", "tv"} {
		if _, ok := foundButtons[want]; !ok {
			t.Errorf("front scan missed expected button %q (found: %v)", want, foundButtons)
		}
	}
	// Verify Y-flip orientation: power/up must have smaller ny (closer to top) than vol_down/tv.
	if pPos, ok1 := foundButtons["power"]; ok1 {
		if tvPos, ok2 := foundButtons["tv"]; ok2 {
			if pPos[1] >= tvPos[1] {
				t.Errorf("Y-flip check failed: power ny=%.2f should be above (<) tv ny=%.2f", pPos[1], tvPos[1])
			}
		}
	}
	if upPos, ok1 := foundButtons["up"]; ok1 {
		if downPos, ok2 := foundButtons["down"]; ok2 {
			if upPos[1] >= downPos[1] {
				t.Errorf("D-Pad Y-flip check failed: up ny=%.2f should be above (<) down ny=%.2f", upPos[1], downPos[1])
			}
		}
	}
	if vuPos, ok1 := foundButtons["vol_up"]; ok1 {
		if vdPos, ok2 := foundButtons["vol_down"]; ok2 {
			if vuPos[1] >= vdPos[1] {
				t.Errorf("Volume Y-flip check failed: vol_up ny=%.2f should be above (<) vol_down ny=%.2f", vuPos[1], vdPos[1])
			}
		}
	}

	// Test resize and rapid 5-slot ring cycling (8 frames > 5 slots).
	for i := 0; i < 8; i++ {
		w, h := 800, 1000
		if i >= 4 {
			w, h = 480, 600
		}
		err := st.Render(stage3d.RenderParams{
			WidthPx:  w,
			HeightPx: h,
			Camera: stage3d.CameraState{
				YawRad:   -0.30 + float64(i)*0.08,
				PitchRad: 0.18,
				Zoom:     1.1,
				DarkMode: i%2 == 1,
			},
		})
		if err != nil {
			t.Fatalf("resize/burst frame %d (%dx%d) failed: %v", i, w, h, err)
		}
	}

	// Give async Metal completion handlers a brief moment to fire before closing.
	time.Sleep(50 * time.Millisecond)

	// HitTest after resize must still hit center cleanly.
	resizedHit := st.HitTest(0.5, 0.5)
	if !resizedHit.OnBody {
		t.Fatalf("expected center hit after resize, got %+v", resizedHit)
	}

	// Close succeeds cleanly; a second Close returns nil or native.ErrClosed safely without panic.
	if err := st.Close(); err != nil {
		t.Fatalf("first Close() failed: %v", err)
	}
	closed = true
	if err := st.Close(); err != nil && !errors.Is(err, native.ErrClosed) {
		t.Fatalf("second Close() unexpected error: %v", err)
	}

	// Post-close Render must fail with native.ErrClosed and HitTest must safely return empty.
	if err := st.Render(heroParams); !errors.Is(err, native.ErrClosed) {
		t.Fatalf("Render after Close: got %v, want native.ErrClosed", err)
	}
	if closedHit := st.HitTest(0.5, 0.5); closedHit.OnBody || closedHit.Button != "" {
		t.Fatalf("HitTest after Close: got %+v, want empty", closedHit)
	}
}

func TestDirectionalAndRockerHighlightRenders(t *testing.T) {
	st, err := stage3d.NewStage()
	if errors.Is(err, errors.ErrUnsupported) && runtime.GOOS != "darwin" {
		t.Skipf("stage3d unsupported on %s", runtime.GOOS)
	}
	if err != nil {
		t.Fatalf("NewStage() failed: %v", err)
	}
	defer func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close() failed: %v", err)
		}
	}()

	tex := native.NewTexture()
	if err := st.Attach(tex); err != nil {
		t.Fatalf("Attach() failed: %v", err)
	}

	frontCam := stage3d.CameraState{Zoom: 1.0, DarkMode: false}
	cases := []struct {
		name    string
		buttons []stage3d.ButtonVisual
	}{
		{"vol_up", []stage3d.ButtonVisual{{Name: "vol_up", Pressed: 1.0, Glow: 0.92, GlowHexRGB: 0xFF6900}}},
		{"vol_down", []stage3d.ButtonVisual{{Name: "vol_down", Pressed: 1.0, Glow: 0.92, GlowHexRGB: 0xFF6900}}},
		{"vol_both", []stage3d.ButtonVisual{
			{Name: "vol_up", Pressed: 0.6, Glow: 0.92, GlowHexRGB: 0xFF6900},
			{Name: "vol_down", Pressed: 0.6, Glow: 0.92, GlowHexRGB: 0xFF6900},
		}},
		{"up", []stage3d.ButtonVisual{{Name: "up", Pressed: 1.0, Glow: 0.92, GlowHexRGB: 0xFF6900}}},
		{"down", []stage3d.ButtonVisual{{Name: "down", Pressed: 1.0, Glow: 0.92, GlowHexRGB: 0xFF6900}}},
		{"left", []stage3d.ButtonVisual{{Name: "left", Pressed: 1.0, Glow: 0.92, GlowHexRGB: 0xFF6900}}},
		{"right", []stage3d.ButtonVisual{{Name: "right", Pressed: 1.0, Glow: 0.92, GlowHexRGB: 0xFF6900}}},
		{"up_right_overlap", []stage3d.ButtonVisual{
			{Name: "up", Pressed: 0.5, Glow: 0.6, GlowHexRGB: 0xFF6900},
			{Name: "right", Pressed: 0.8, Glow: 0.92, GlowHexRGB: 0xFF6900},
		}},
		{"ok", []stage3d.ButtonVisual{{Name: "ok", Pressed: 1.0, Glow: 0.92, GlowHexRGB: 0xFF6900}}},
		{"power", []stage3d.ButtonVisual{{Name: "power", Pressed: 1.0, Glow: 0.92, GlowHexRGB: 0xFF6900}}},
		{"voice", []stage3d.ButtonVisual{{Name: "voice", Pressed: 0.85, Glow: 0.90, GlowHexRGB: 0xFF3B30}}},
		{"tv", []stage3d.ButtonVisual{{Name: "tv", Pressed: 1.0, Glow: 0.92, GlowHexRGB: 0xFF6900}}},
		{"resting", nil},
	}

	for _, tc := range cases {
		if err := st.Render(stage3d.RenderParams{
			WidthPx:  320,
			HeightPx: 480,
			Camera:   frontCam,
			Buttons:  tc.buttons,
		}); err != nil {
			t.Fatalf("Render(%s) failed: %v", tc.name, err)
		}
	}
	time.Sleep(50 * time.Millisecond)
}
