package uiapp

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/egoist/mygo/ui"

	"xiaomi-remote/internal/atvv"
)

//go:embed assets/rc003_ui_transparent.png
var rc003RenderPNG []byte

//go:embed assets/ui_anchors.json
var rc003AnchorsJSON []byte

// remoteBitmapMaxSide matches the maximum displayed 3D remote height (535pt) at 2x Retina (1070px),
// reducing decoded CPU & Metal GPU texture memory by ~4.8x (288x1070 ~1.2MB vs 628x2336 ~5.9MB)
// with identical Retina sharpness and unchanged normalized [0, 1] button anchors.
const remoteBitmapMaxSide = 1070

// RemoteAnchor defines a normalized [0, 1] button hit region relative to the transparent 3D render.
type RemoteAnchor struct {
	CX    float64 `json:"cx"`
	CY    float64 `json:"cy"`
	RX    float64 `json:"rx"`
	RY    float64 `json:"ry"`
	Shape string  `json:"shape"`
}

// RemoteAnchorSpec matches assets/ui_anchors.json exported by the Blender RC003 pipeline.
type RemoteAnchorSpec struct {
	Image     string                            `json:"image"`
	Width     int                               `json:"width"`
	Height    int                               `json:"height"`
	PaddingPx int                               `json:"padding_px"`
	Buttons   map[atvv.RemoteButton]RemoteAnchor `json:"buttons"`
}

var (
	remoteAssetOnce sync.Once
	remoteAssetImg  *ui.Bitmap
	remoteAssetSpec RemoteAnchorSpec
	remoteAssetErr  error
)

func loadRemoteAssets() (*ui.Bitmap, RemoteAnchorSpec, error) {
	remoteAssetOnce.Do(func() {
		var spec RemoteAnchorSpec
		if err := json.Unmarshal(rc003AnchorsJSON, &spec); err != nil {
			remoteAssetErr = fmt.Errorf("parse rc003 ui_anchors.json: %w", err)
			return
		}
		if spec.Width <= 0 || spec.Height <= 0 {
			remoteAssetErr = fmt.Errorf("invalid rc003 image dimensions: %dx%d", spec.Width, spec.Height)
			return
		}
		img, err := ui.DecodeBitmapScaled(rc003RenderPNG, remoteBitmapMaxSide)
		if err != nil {
			remoteAssetErr = fmt.Errorf("decode rc003_ui_transparent.png: %w", err)
			return
		}
		remoteAssetSpec = spec
		remoteAssetImg = img
	})
	return remoteAssetImg, remoteAssetSpec, remoteAssetErr
}

// LoadedRemoteAssets exposes embedded 3D remote asset metadata for verification tests.
func LoadedRemoteAssets() (width, height int, anchors map[atvv.RemoteButton]RemoteAnchor, err error) {
	img, spec, loadErr := loadRemoteAssets()
	if loadErr != nil {
		return 0, 0, nil, loadErr
	}
	if img == nil {
		return 0, 0, nil, fmt.Errorf("decoded rc003 image is nil")
	}
	cp := make(map[atvv.RemoteButton]RemoteAnchor, len(spec.Buttons))
	for k, v := range spec.Buttons {
		cp[k] = v
	}
	return spec.Width, spec.Height, cp, nil
}
