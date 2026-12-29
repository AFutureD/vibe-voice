// Package stage3d defines the Go interface contract for the native macOS 3D product stage
// rendering the Xiaomi RC003 remote directly into a zero-copy GPU native.Texture via
// SceneKit, Metal, and IOSurface.
package stage3d

import (
	"io"

	"github.com/egoist/mygo/native"
)

// CameraState describes the interactive 3D orbit/zoom pose of the remote.
type CameraState struct {
	YawRad   float64 // Y-axis rotation (drag X)
	PitchRad float64 // X-axis tilt (drag Y, clamped e.g. [-1.35, +1.35])
	RollRad  float64 // Z-axis subtle tilt (optional, default 0)
	Zoom     float64 // 1.0 = default hero framing (clamped [0.75, 1.75])
	DarkMode bool    // Adjusts studio exposure/IBL for dark vs light surfaces
}

// ButtonVisual drives physical press depression, rocker tilt, and emissive glow per button.
// Key names match logical button IDs:
// "power", "voice", "ok", "up", "down", "left", "right", "back", "home", "menu", "vol_up", "vol_down", "tv", "led"
type ButtonVisual struct {
	Name       string
	Pressed    float64 // 0..1 physical travel (0.55 mm Z-depression, or ±2.5° D-Pad / ±2.2° Volume tilt)
	Glow       float64 // 0..1 emission intensity (e.g. pairing pulse, voice pulse, hover/press highlight)
	GlowHexRGB uint32  // 0xFF6900 (Xiaomi Orange), 0x38BDF8 (Voice cyan), 0x22C55E (Connected LED), etc.
}

// RenderParams holds the complete per-frame state submitted from Go to Swift.
type RenderParams struct {
	WidthPx  int            // Physical pixel width (e.g. int(rect.W * scale))
	HeightPx int            // Physical pixel height (e.g. int(rect.H * scale))
	Camera   CameraState
	Buttons  []ButtonVisual // Only non-resting buttons need to be included
}

// HitResult identifies which 3D remote control was clicked/hovered at a normalized viewport point.
type HitResult struct {
	Button string // "", "power", "voice", "ok", "up", "down", "left", "right", "back", "home", "menu", "vol_up", "vol_down", "tv"
	OnBody bool   // true if pointer hit the aluminum shell / endcap (for cursor feedback)
}

// Package errors returned by the native stage3d implementation.
var (
	ErrModelNotFound    = native.NewError("model_not_found")
	ErrMetalUnavailable = native.NewError("metal_unavailable")
	ErrNotAttached      = native.NewError("not_attached")
	ErrInvalidSize      = native.NewError("invalid_size")
)

// Stage renders the interactive 3D Xiaomi RC003 model directly into a zero-copy GPU native.Texture.
//
//mygo:native
type Stage interface {
	io.Closer
	// Attach binds the target *native.Texture that Render() presents IOSurface frames into.
	Attach(tex *native.Texture) error
	// Render encodes a single offscreen Metal 4xMSAA SceneKit frame and presents it asynchronously
	// via cb.addCompletedHandler -> tex.present(ioSurface). Non-blocking (~0.04 ms CPU encode).
	Render(params RenderParams) error
	// HitTest maps normalized top-left viewport coordinates (nx, ny in [0, 1]) to a 3D button ID.
	HitTest(nx, ny float64) HitResult
}
