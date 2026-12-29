package uiapp

import (
	"math"
	"sort"
	"sync"
	"time"

	"github.com/egoist/mygo/native"

	"xiaomi-remote/internal/atvv"
	"xiaomi-remote/modules/stage3d"
)

// Stage3DFactory constructs a native 3D stage backend (e.g. stage3d.NewStage on macOS).
// When nil or returning an error, the Home stage falls back cleanly to the embedded 2D render.
type Stage3DFactory func() (stage3d.Stage, error)

const (
	// Straight upright default & reset pose (0° yaw, 0° pitch, 0° roll, 1.0x zoom).
	StageDefaultYaw   = 0.0
	StageDefaultPitch = 0.0
	StageDefaultRoll  = 0.0
	StageDefaultZoom  = 1.0

	maxPitchRad     = math.Pi / 4 // ±45° pitch clamp (full 360° yaw remains unrestricted)
	stageMinPitch   = -maxPitchRad
	stageMaxPitch   = maxPitchRad
	stageMinZoom    = 0.75
	stageMaxZoom    = 1.75
	stageMaxPixel   = 1600
	stageMinPixel   = 64
	stageInertiaTau = 6.5  // exponential angular damping exp(-6.5 * dt)
	stageTapMaxPxSq = 25.0 // <= 5 DIP travel does not fling inertia
)

const (
	stageGlowOrangeRGB uint32 = 0xFF6900
	stageGlowGreenRGB  uint32 = 0x22C55E
	stageGlowVoiceRGB  uint32 = 0xFF3B30
)

// StageInput captures the live external hardware/preview state fed into Stage3DController.Step.
type StageInput struct {
	Connected       bool
	PairingGuide    bool // true when unpaired/disconnected or previewing unpaired guidance
	VoiceActive     bool
	VoiceLevel      float64 // 0..1 normalized voice level for subtle Btn_Voice breathing
	ActiveButtons   map[atvv.RemoteButton]bool
	ReduceMotion    bool
	DarkMode        bool
	WidthPx         int
	HeightPx        int
}

// Stage3DController owns the 3D camera physics (drag orbit, exponential inertia,
// scroll/pinch zoom, double-click spring reset), native.Texture attachment,
// pure hardware digital-twin button/LED state, and 0%-idle dirty tracking.
type Stage3DController struct {
	mu sync.Mutex

	factory Stage3DFactory
	stage   stage3d.Stage
	tex     *native.Texture
	initErr error
	inited  bool
	closed  bool

	// Camera pose & physics
	yaw        float64
	pitch      float64
	zoom       float64
	targetZoom float64
	velYaw     float64
	velPitch   float64
	resetting  bool
	dragging   bool

	// Pointer tracking for drag orbit & inertia
	dragStartX    float32
	dragStartY    float32
	lastPointerX  float32
	lastPointerY  float32
	lastPointerAt time.Time
	dragTravelSq  float64
	lastViewportW float32
	lastViewportH float32

	// Hardware button release decay (exclusively driven by real physical remote presses)
	btnDecay map[string]float64

	// Render state dirty tracking for true 0%-idle rendering
	lastStepAt       time.Time
	animStartAt      time.Time
	lastWidthPx      int
	lastHeightPx     int
	lastDarkMode     bool
	lastRenderedPose stage3d.CameraState
	lastButtonHash   string
	hasRendered      bool
	dirty            bool
}

// NewStage3DController initializes a Stage3DController at the straight upright default pose.
func NewStage3DController(factory Stage3DFactory) *Stage3DController {
	return &Stage3DController{
		factory:    factory,
		yaw:        StageDefaultYaw,
		pitch:      StageDefaultPitch,
		zoom:       StageDefaultZoom,
		targetZoom: StageDefaultZoom,
		btnDecay:   make(map[string]float64),
		dirty:      true,
	}
}

// EnsureReady lazily initializes the native stage and attaches its zero-copy GPU texture.
// Returns true when native 3D Metal rendering is active; false falls back to the 2D studio asset.
func (c *Stage3DController) EnsureReady() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ensureReadyLocked()
}

func (c *Stage3DController) ensureReadyLocked() bool {
	if c.closed {
		return false
	}
	if c.inited {
		return c.stage != nil && c.tex != nil && c.initErr == nil
	}
	c.inited = true
	if c.factory == nil {
		return false
	}
	st, err := c.factory()
	if err != nil || st == nil {
		c.initErr = err
		return false
	}
	tex := native.NewTexture()
	if err := st.Attach(tex); err != nil {
		_ = st.Close()
		c.initErr = err
		return false
	}
	c.stage = st
	c.tex = tex
	c.dirty = true
	return true
}

// Texture returns the zero-copy GPU native.Texture when native 3D rendering is ready, else nil.
func (c *Stage3DController) Texture() *native.Texture {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.stage == nil || c.initErr != nil {
		return nil
	}
	return c.tex
}

// Close releases the underlying native Metal Stage cleanly. Safe to call multiple times.
func (c *Stage3DController) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	st := c.stage
	c.stage = nil
	c.mu.Unlock()
	if st != nil {
		return st.Close()
	}
	return nil
}

// MarkDirty forces a single re-render on the next Draw pass (e.g., external BLE state change).
func (c *Stage3DController) MarkDirty() {
	c.mu.Lock()
	c.dirty = true
	c.mu.Unlock()
}

// Pose returns the current (yaw, pitch, zoom) camera pose.
func (c *Stage3DController) Pose() (yaw, pitch, zoom float64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.yaw, c.pitch, c.zoom
}

// IsDragging reports whether a primary pointer drag is currently in progress.
func (c *Stage3DController) IsDragging() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.dragging
}

// SetViewport records the latest element DIP dimensions.
func (c *Stage3DController) SetViewport(w, h float32) {
	c.mu.Lock()
	c.lastViewportW = w
	c.lastViewportH = h
	c.mu.Unlock()
}

// BeginDrag starts a pointer press/drag interaction. Returns true if a double-click reset triggered.
func (c *Stage3DController) BeginDrag(x, y float32, clicks int, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if clicks >= 2 {
		c.dragging = false
		c.velYaw = 0
		c.velPitch = 0
		// Normalize yaw into [-pi, pi] so multi-turn spins reset along the shortest angular path.
		c.yaw = wrapAngleRad(c.yaw)
		c.resetting = true
		c.targetZoom = StageDefaultZoom
		c.dirty = true
		return true
	}
	c.dragging = true
	c.resetting = false
	c.velYaw = 0
	c.velPitch = 0
	c.dragStartX = x
	c.dragStartY = y
	c.lastPointerX = x
	c.lastPointerY = y
	c.lastPointerAt = now
	c.dragTravelSq = 0
	return false
}

// UpdateDrag applies a pointer drag delta to camera yaw/pitch and tracks angular velocity.
func (c *Stage3DController) UpdateDrag(x, y float32, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.dragging {
		return false
	}
	dx := float64(x - c.lastPointerX)
	dy := float64(y - c.lastPointerY)
	if dx == 0 && dy == 0 {
		return false
	}
	c.lastPointerX = x
	c.lastPointerY = y

	totalDX := float64(x - c.dragStartX)
	totalDY := float64(y - c.dragStartY)
	if d2 := totalDX*totalDX + totalDY*totalDY; d2 > c.dragTravelSq {
		c.dragTravelSq = d2
	}

	// Sensitivity tuned for natural 360-degree product turntable feel (~2.2 rad across 280 DIP).
	const radPerDIP = 0.0085
	dYaw := dx * radPerDIP
	dPitch := dy * radPerDIP

	c.yaw += dYaw
	c.pitch = clampFloat64(c.pitch+dPitch, stageMinPitch, stageMaxPitch)

	dt := now.Sub(c.lastPointerAt).Seconds()
	if dt > 0.001 && dt < 0.15 {
		instYaw := dYaw / dt
		instPitch := dPitch / dt
		// Blend instantaneous velocity for silky release coasting.
		c.velYaw = clampFloat64(c.velYaw*0.35+instYaw*0.65, -14.0, 14.0)
		c.velPitch = clampFloat64(c.velPitch*0.35+instPitch*0.65, -10.0, 10.0)
	}
	c.lastPointerAt = now
	c.dirty = true
	return true
}

// EndDrag completes a pointer drag interaction.
// In-app clicks never highlight or trigger 3D buttons (the remote is a pure hardware digital twin).
func (c *Stage3DController) EndDrag(x, y float32, canceled bool, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.dragging {
		return
	}
	c.dragging = false

	totalDX := float64(x - c.dragStartX)
	totalDY := float64(y - c.dragStartY)
	if d2 := totalDX*totalDX + totalDY*totalDY; d2 > c.dragTravelSq {
		c.dragTravelSq = d2
	}

	if canceled || c.dragTravelSq <= stageTapMaxPxSq || now.Sub(c.lastPointerAt) > 90*time.Millisecond {
		// Stationary tap, canceled drag, or rested pointer -> zero fling inertia, zero button side-effects.
		c.velYaw = 0
		c.velPitch = 0
		return
	}
	if math.Abs(c.velYaw) > 0.005 || math.Abs(c.velPitch) > 0.005 {
		c.dirty = true
	}
}

// ApplyZoomDelta applies scroll-wheel vertical delta to smooth targetZoom.
func (c *Stage3DController) ApplyZoomDelta(dy float32) bool {
	if dy == 0 {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// Negative scroll up or positive scroll down: gentle exponential zoom factor.
	factor := math.Exp(float64(-dy) * 0.0022)
	next := clampFloat64(c.targetZoom*factor, stageMinZoom, stageMaxZoom)
	if math.Abs(next-c.targetZoom) < 1e-4 {
		return false
	}
	c.targetZoom = next
	c.resetting = false
	c.dirty = true
	return true
}

// ApplyPinchScale applies a trackpad pinch scale multiplier to targetZoom.
func (c *Stage3DController) ApplyPinchScale(scale float32) bool {
	if scale <= 0 || math.Abs(float64(scale-1.0)) < 1e-4 {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	next := clampFloat64(c.targetZoom*float64(scale), stageMinZoom, stageMaxZoom)
	if math.Abs(next-c.targetZoom) < 1e-4 {
		return false
	}
	c.targetZoom = next
	c.resetting = false
	c.dirty = true
	return true
}

// TriggerReset initiates a smooth shortest-path spring return to the straight upright default pose.
func (c *Stage3DController) TriggerReset() {
	c.mu.Lock()
	c.dragging = false
	c.velYaw = 0
	c.velPitch = 0
	c.yaw = wrapAngleRad(c.yaw)
	c.resetting = true
	c.targetZoom = StageDefaultZoom
	c.dirty = true
	c.mu.Unlock()
}

// Step advances physics/springs/pulses and produces RenderParams if a new GPU frame is needed.
//
// Returns:
//   - params: exact stage3d.RenderParams ready to submit to Stage.Render
//   - shouldRender: true ONLY when camera, size, theme, or hardware button visuals changed
//   - stillActive: true ONLY while inertia, spring reset, or active hardware glow pulse needs 60fps.
//     When false, the UI stops calling AnimationFrameRate -> 0.0% idle CPU & GPU!
func (c *Stage3DController) Step(now time.Time, in StageInput) (params stage3d.RenderParams, shouldRender bool, stillActive bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.animStartAt.IsZero() {
		c.animStartAt = now
	}
	dt := now.Sub(c.lastStepAt).Seconds()
	if c.lastStepAt.IsZero() || dt <= 0 || dt > 0.1 {
		dt = 1.0 / 60.0
	}
	c.lastStepAt = now

	// 1. Camera inertia & spring reset physics.
	if c.resetting {
		if in.ReduceMotion {
			c.yaw = StageDefaultYaw
			c.pitch = StageDefaultPitch
			c.zoom = StageDefaultZoom
			c.targetZoom = StageDefaultZoom
			c.resetting = false
		} else {
			alpha := 1.0 - math.Exp(-10.0*dt)
			dyaw := shortestAngleDiff(c.yaw, StageDefaultYaw)
			dpitch := StageDefaultPitch - c.pitch
			dzoom := StageDefaultZoom - c.zoom
			c.yaw = wrapAngleRad(c.yaw + dyaw*alpha)
			c.pitch = clampFloat64(c.pitch+dpitch*alpha, stageMinPitch, stageMaxPitch)
			c.zoom += dzoom * alpha
			if math.Abs(dyaw) < 0.002 && math.Abs(dpitch) < 0.002 && math.Abs(dzoom) < 0.002 {
				c.yaw = StageDefaultYaw
				c.pitch = StageDefaultPitch
				c.zoom = StageDefaultZoom
				c.targetZoom = StageDefaultZoom
				c.resetting = false
			} else {
				stillActive = true
			}
		}
		c.dirty = true
	} else if !c.dragging && (math.Abs(c.velYaw) > 0.005 || math.Abs(c.velPitch) > 0.005) {
		if in.ReduceMotion {
			c.velYaw = 0
			c.velPitch = 0
		} else {
			c.yaw += c.velYaw * dt
			nextPitch := c.pitch + c.velPitch*dt
			if nextPitch <= stageMinPitch || nextPitch >= stageMaxPitch {
				c.pitch = clampFloat64(nextPitch, stageMinPitch, stageMaxPitch)
				c.velPitch = 0
			} else {
				c.pitch = nextPitch
			}
			damp := math.Exp(-stageInertiaTau * dt)
			c.velYaw *= damp
			c.velPitch *= damp
			if math.Abs(c.velYaw) < 0.005 {
				c.velYaw = 0
			}
			if math.Abs(c.velPitch) < 0.005 {
				c.velPitch = 0
			}
			if c.velYaw != 0 || c.velPitch != 0 {
				stillActive = true
			}
		}
		c.dirty = true
	}

	// Smooth zoom spring toward targetZoom.
	if math.Abs(c.targetZoom-c.zoom) > 0.001 {
		if in.ReduceMotion {
			c.zoom = c.targetZoom
		} else {
			alpha := 1.0 - math.Exp(-14.0*dt)
			c.zoom += (c.targetZoom - c.zoom) * alpha
			if math.Abs(c.targetZoom-c.zoom) <= 0.001 {
				c.zoom = c.targetZoom
			} else {
				stillActive = true
			}
		}
		c.dirty = true
	}

	// 2. Build dynamic button visuals strictly from hardware state (pairing guide, physical keys, voice glow, LED).
	btnMap := make(map[string]stage3d.ButtonVisual, 6)
	mergeBtn := func(name string, pressed, glow float64, rgb uint32) {
		cur, exists := btnMap[name]
		if !exists {
			btnMap[name] = stage3d.ButtonVisual{
				Name:       name,
				Pressed:    clampFloat64(pressed, 0, 1),
				Glow:       clampFloat64(glow, 0, 1),
				GlowHexRGB: rgb,
			}
			return
		}
		if pressed > cur.Pressed {
			cur.Pressed = clampFloat64(pressed, 0, 1)
		}
		if glow > cur.Glow {
			cur.Glow = clampFloat64(glow, 0, 1)
			cur.GlowHexRGB = rgb
		}
		btnMap[name] = cur
	}

	// 2a. Unpaired / Disconnected pairing guidance: rhythmic Xiaomi Orange pulse on Home + Menu + LED.
	if in.PairingGuide {
		var glow, press, ledGlow float64
		if in.ReduceMotion {
			glow = 0.88
			press = 0.45
			ledGlow = 0.72
		} else {
			elapsed := now.Sub(c.animStartAt).Seconds()
			// Calm ~1.9s studio breathing curve (0..1)
			phase := 0.5 - 0.5*math.Cos(elapsed*2*math.Pi/1.9)
			glow = 0.30 + 0.70*phase
			press = 0.12 + 0.58*math.Pow(phase, 1.35)
			ledGlow = 0.25 + 0.70*phase
			stillActive = true
		}
		mergeBtn("home", press, glow, stageGlowOrangeRGB)
		mergeBtn("menu", press, glow, stageGlowOrangeRGB)
		mergeBtn("led", 0, ledGlow, stageGlowOrangeRGB)
	} else if in.Connected {
		// Calm steady connected green LED when paired & idle (zero animation needed!).
		mergeBtn("led", 0, 0.48, stageGlowGreenRGB)
	}

	// 2b. Real-time physical remote button presses + smooth release decay.
	activeIDs := make(map[string]bool, len(in.ActiveButtons))
	for btn, down := range in.ActiveButtons {
		if !down {
			continue
		}
		if id := remoteButtonToStageID(btn); id != "" {
			activeIDs[id] = true
			c.btnDecay[id] = 1.0
		}
	}
	for id, val := range c.btnDecay {
		if !activeIDs[id] {
			if in.ReduceMotion {
				delete(c.btnDecay, id)
				continue
			}
			val *= math.Exp(-14.0 * dt)
			if val < 0.02 {
				delete(c.btnDecay, id)
				continue
			}
			c.btnDecay[id] = val
			stillActive = true
		}
		mergeBtn(id, val, val*0.92, stageGlowOrangeRGB)
	}

	// 2c. Voice streaming drives Btn_Voice depression & pulsing glow + Bottom_LED pulse.
	if in.VoiceActive {
		var vGlow, vPress float64
		if in.ReduceMotion {
			vGlow = 0.85
			vPress = 0.80
		} else {
			elapsed := now.Sub(c.animStartAt).Seconds()
			breath := 0.5 + 0.5*math.Sin(elapsed*2*math.Pi*1.4)
			lvl := clampFloat64(in.VoiceLevel, 0, 1)
			vGlow = clampFloat64(0.55+0.25*breath+0.35*lvl, 0, 1)
			vPress = 0.85
			stillActive = true
		}
		mergeBtn("voice", vPress, vGlow, stageGlowVoiceRGB)
		mergeBtn("led", 0, 0.85, stageGlowVoiceRGB)
	}

	// Deterministic sorted ButtonVisual slice.
	buttons := make([]stage3d.ButtonVisual, 0, len(btnMap))
	for _, bv := range btnMap {
		buttons = append(buttons, bv)
	}
	sort.Slice(buttons, func(i, j int) bool {
		return buttons[i].Name < buttons[j].Name
	})

	// 3. Proportionally clamp pixel dimensions to [64, 1600] preserving exact viewport aspect!
	wPx, hPx := clampStageSize(in.WidthPx, in.HeightPx)

	cam := stage3d.CameraState{
		YawRad:   c.yaw,
		PitchRad: clampFloat64(c.pitch, stageMinPitch, stageMaxPitch),
		RollRad:  StageDefaultRoll,
		Zoom:     c.zoom,
		DarkMode: in.DarkMode,
	}

	btnHash := encodeButtonStateHash(buttons)
	if !c.hasRendered ||
		c.dirty ||
		wPx != c.lastWidthPx ||
		hPx != c.lastHeightPx ||
		in.DarkMode != c.lastDarkMode ||
		cam != c.lastRenderedPose ||
		btnHash != c.lastButtonHash {
		shouldRender = true
		c.hasRendered = true
		c.dirty = false
		c.lastWidthPx = wPx
		c.lastHeightPx = hPx
		c.lastDarkMode = in.DarkMode
		c.lastRenderedPose = cam
		c.lastButtonHash = btnHash
	}

	params = stage3d.RenderParams{
		WidthPx:  wPx,
		HeightPx: hPx,
		Camera:   cam,
		Buttons:  buttons,
	}
	return params, shouldRender, stillActive
}

// RenderFrame steps physics/state and submits a Metal frame if needed.
// Returns (renderedNative3D, stillActive).
func (c *Stage3DController) RenderFrame(now time.Time, in StageInput) (nativeActive bool, stillActive bool) {
	c.mu.Lock()
	ready := c.ensureReadyLocked()
	st := c.stage
	c.mu.Unlock()

	params, shouldRender, active := c.Step(now, in)
	if !ready || st == nil {
		return false, active
	}
	if shouldRender {
		_ = st.Render(params)
	}
	return true, active
}

func remoteButtonToStageID(btn atvv.RemoteButton) string {
	switch btn {
	case atvv.ButtonPower:
		return "power"
	case atvv.ButtonVoice:
		return "voice"
	case atvv.ButtonOK:
		return "ok"
	case atvv.ButtonUp:
		return "up"
	case atvv.ButtonDown:
		return "down"
	case atvv.ButtonLeft:
		return "left"
	case atvv.ButtonRight:
		return "right"
	case atvv.ButtonBack:
		return "back"
	case atvv.ButtonHome:
		return "home"
	case atvv.ButtonMenu:
		return "menu"
	case atvv.ButtonVolUp:
		return "vol_up"
	case atvv.ButtonVolDown:
		return "vol_down"
	case atvv.ButtonTV:
		return "tv"
	default:
		return ""
	}
}

func clampStageSize(w, h int) (int, int) {
	if w < stageMinPixel {
		w = stageMinPixel
	}
	if h < stageMinPixel {
		h = stageMinPixel
	}
	if w > stageMaxPixel || h > stageMaxPixel {
		scale := float64(stageMaxPixel) / float64(max(w, h))
		w = max(stageMinPixel, int(math.Round(float64(w)*scale)))
		h = max(stageMinPixel, int(math.Round(float64(h)*scale)))
	}
	return w, h
}

func clampFloat64(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func wrapAngleRad(a float64) float64 {
	if math.IsNaN(a) || math.IsInf(a, 0) {
		return 0
	}
	w := math.Remainder(a, 2*math.Pi)
	if w == 0 {
		return 0
	}
	return w
}

func shortestAngleDiff(from, to float64) float64 {
	return wrapAngleRad(to - from)
}

func encodeButtonStateHash(buttons []stage3d.ButtonVisual) string {
	if len(buttons) == 0 {
		return ""
	}
	// Compact deterministic fingerprint quantized to 1/1000 so tiny fp noise never causes spurious frames.
	buf := make([]byte, 0, len(buttons)*24)
	for _, b := range buttons {
		buf = append(buf, b.Name...)
		buf = append(buf, ':')
		buf = appendInt(buf, int(math.Round(b.Pressed*1000)))
		buf = append(buf, ',')
		buf = appendInt(buf, int(math.Round(b.Glow*1000)))
		buf = append(buf, ',')
		buf = appendInt(buf, int(b.GlowHexRGB))
		buf = append(buf, ';')
	}
	return string(buf)
}

func appendInt(dst []byte, v int) []byte {
	if v == 0 {
		return append(dst, '0')
	}
	if v < 0 {
		dst = append(dst, '-')
		v = -v
	}
	var tmp [20]byte
	i := len(tmp)
	for v > 0 {
		i--
		tmp[i] = byte('0' + v%10)
		v /= 10
	}
	return append(dst, tmp[i:]...)
}
