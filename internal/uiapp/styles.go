package uiapp

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Semantic Light/Dark adaptive colors (declared once at package level).
// Follows Apple macOS Settings 1-layer surface elevation:
// subtle cool-neutral canvas -> crisp single-layer white surfaces + whisper-quiet hairlines.
var (
	colorSidebarBg    = s.LightDark(s.Hex("#EFEFF3"), s.Hex("#181A1F"))
	colorCanvasBg     = s.LightDark(s.Hex("#F5F6F8"), s.Hex("#141518"))
	colorCardBg       = s.LightDark(s.Hex("#FFFFFF"), s.Hex("#1E1F23"))
	colorSubCardBg    = s.LightDark(s.Hex("#F4F5F7"), s.Hex("#25272E"))
	colorNavActiveBg  = s.LightDark(s.Hex("#E7EEF9"), s.Hex("#25324A"))
	colorNavHoverBg   = s.LightDark(s.Hex("#E5E7EC"), s.Hex("#23262E"))
	colorHairline     = s.LightDark(s.RGBA(0, 0, 0, 0.065), s.RGBA(255, 255, 255, 0.08))
	colorDivider      = s.LightDark(s.RGBA(0, 0, 0, 0.06), s.RGBA(255, 255, 255, 0.07))
	colorMiOrange     = s.LightDark(s.Hex("#FF6900"), s.Hex("#FF7A1A"))
	colorMiOrangeSoft = s.LightDark(s.Hex("#FFF1E6"), s.Hex("#3D2414"))

	colorSuccessBg = s.LightDark(s.Hex("#E8F7EE"), s.Hex("#173325"))
	colorSuccessFg = s.LightDark(s.Hex("#15803D"), s.Hex("#4ADE80"))
	colorWarnBg    = s.LightDark(s.Hex("#FEF5E7"), s.Hex("#3A2B14"))
	colorWarnFg    = s.LightDark(s.Hex("#B45309"), s.Hex("#FBBF24"))
	colorDangerBg  = s.LightDark(s.Hex("#FEECEB"), s.Hex("#3B1B1D"))
	colorDangerFg  = s.LightDark(s.Hex("#B91C1C"), s.Hex("#F87171"))
	colorAccentBg  = s.LightDark(s.Hex("#EAF2FF"), s.Hex("#1A2D4A"))
	colorAccentFg  = s.LightDark(s.Hex("#0A84FF"), s.Hex("#60A5FA"))
	colorMutedBg   = s.LightDark(s.Hex("#EFEFF2"), s.Hex("#282C36"))

	// Hardware Studio Stage & Physical Button Medallions (RC003 tactile identity).
	colorStudioStage       = s.LightDark(s.Hex("#ECEEF2"), s.Hex("#1A1B1E"))
	colorMedallionSilver   = s.LightDark(s.Hex("#E5E7EB"), s.Hex("#323438"))
	colorMedallionSilverFg = s.LightDark(s.Hex("#374151"), s.Hex("#E5E7EB"))
	colorMedallionDark     = s.LightDark(s.Hex("#2A2C30"), s.Hex("#353840"))
	colorMedallionDarkFg   = s.Hex("#F3F4F6")

	// Tactile Keycap & Hold Pills.
	colorKeycapBg          = s.LightDark(s.Hex("#FFFFFF"), s.Hex("#272930"))
	colorKeycapHoverBg     = s.LightDark(s.Hex("#F8F9FB"), s.Hex("#2F323B"))
	colorKeycapBorder      = s.LightDark(s.RGBA(0, 0, 0, 0.12), s.RGBA(255, 255, 255, 0.14))
	colorKeycapGhostBorder = s.LightDark(s.RGBA(0, 0, 0, 0.16), s.RGBA(255, 255, 255, 0.16))
	colorHoldPillBg        = s.LightDark(s.Hex("#F3F4F6"), s.Hex("#262931"))
	colorRowSelectedBg     = s.LightDark(s.RGBA(10, 132, 255, 0.07), s.RGBA(10, 132, 255, 0.14))
	colorRowSelectedBar    = s.LightDark(s.Hex("#0A84FF"), s.Hex("#3B82F6"))
	colorRowHoverBg        = s.LightDark(s.RGBA(0, 0, 0, 0.025), s.RGBA(255, 255, 255, 0.035))

	// Remote preview & hotspot highlight colors.
	colorRemotePowerDot    = s.Hex("#EF4444")
	colorRemoteSelected    = s.Hex("#0A84FF")
	colorRemotePressGlow   = s.Hex("#F97316")
	colorRemoteVoiceBorder = s.LightDark(s.Hex("#7C6AE6"), s.Hex("#6D5DD3"))
	colorWaveformBg        = s.LightDark(s.Hex("#F4F5F8"), s.Hex("#16181D"))
	colorWaveformIdleBar   = s.LightDark(s.Hex("#CBD5E1"), s.Hex("#334155"))

	// Apple Voice Memos–grade live waveform studio palette (waveform-spec.md §1.5).
	colorWaveStageBg      = s.LightDark(s.Hex("#F8F9FB"), s.Hex("#13151A"))
	colorWaveRulerBg      = s.LightDark(s.Hex("#F2F4F7"), s.Hex("#181A20"))
	colorWaveRulerLine    = s.LightDark(s.RGBA(0, 0, 0, 0.07), s.RGBA(255, 255, 255, 0.08))
	colorWaveTickMajor    = s.LightDark(s.RGBA(0, 0, 0, 0.28), s.RGBA(255, 255, 255, 0.30))
	colorWaveTickMinor    = s.LightDark(s.RGBA(0, 0, 0, 0.12), s.RGBA(255, 255, 255, 0.13))
	colorWaveAxisAhead    = s.LightDark(s.RGBA(0, 0, 0, 0.11), s.RGBA(255, 255, 255, 0.13))
	colorWaveAxisBehind   = s.LightDark(s.RGBA(0, 0, 0, 0.045), s.RGBA(255, 255, 255, 0.055))
	colorWaveRecBar       = s.LightDark(s.Hex("#FF3B30"), s.Hex("#FF453A"))
	colorWaveRecFloor     = s.LightDark(s.RGBA(255, 59, 48, 0.40), s.RGBA(255, 69, 58, 0.42))
	colorWaveWarnBar      = s.LightDark(s.Hex("#FF9500"), s.Hex("#FF9F0A"))
	colorWaveCritBar      = s.LightDark(s.Hex("#D70015"), s.Hex("#FF375F"))
	colorWaveFrozenBar    = s.LightDark(s.RGBA(28, 28, 30, 0.34), s.RGBA(235, 235, 245, 0.32))
	colorWaveDormantDot   = s.LightDark(s.RGBA(0, 0, 0, 0.13), s.RGBA(255, 255, 255, 0.14))
	colorWavePlayheadLive = s.LightDark(s.Hex("#FF3B30"), s.Hex("#FF453A"))
	colorWavePlayheadIdle = s.LightDark(s.Hex("#0A84FF"), s.Hex("#60A5FA"))

	// Minimalist 3D Home Studio canvas accents.
	colorHomeStudioCenter    = s.LightDark(s.RGBA(255, 255, 255, 0.72), s.RGBA(255, 255, 255, 0.045))
	colorHomeStudioWarmHalo  = s.LightDark(s.RGBA(255, 105, 0, 0.085), s.RGBA(255, 122, 26, 0.11))
	colorHomeStudioVoiceHalo = s.LightDark(s.RGBA(255, 59, 48, 0.065), s.RGBA(255, 69, 58, 0.09))
	colorHomeHintText        = s.LightDark(s.RGBA(0, 0, 0, 0.34), s.RGBA(255, 255, 255, 0.34))
	colorHomeDockBg          = s.LightDark(s.RGBA(255, 255, 255, 0.90), s.RGBA(26, 28, 34, 0.92))
	colorHomeDockShadow      = s.LightDark(s.RGBA(0, 0, 0, 0.07), s.RGBA(0, 0, 0, 0.38))

	// Activity heatmap 5 intensity levels.
	colorHeat0 = s.LightDark(s.Hex("#EBEDF0"), s.Hex("#242933"))
	colorHeat1 = s.LightDark(s.Hex("#FED7AA"), s.Hex("#543018"))
	colorHeat2 = s.LightDark(s.Hex("#FDBA74"), s.Hex("#8A4617"))
	colorHeat3 = s.LightDark(s.Hex("#FB923C"), s.Hex("#C25B12"))
	colorHeat4 = s.LightDark(s.Hex("#EA580C"), s.Hex("#FF7A1A"))

	// Tactile macOS keycap bottom shadow (shared pointer).
	shadowKeycap = []s.BoxShadow{
		{Y: 1, Blur: 0, Color: s.LightDark(s.RGBA(0, 0, 0, 0.09), s.RGBA(0, 0, 0, 0.42))},
		{Y: 1, Blur: 2, Color: s.LightDark(s.RGBA(0, 0, 0, 0.04), s.RGBA(0, 0, 0, 0.2))},
	}
)

// Shared package-level style bundles (zero-alloc mounting).
var (
	stRootRow = s.Of(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Align(s.Stretch),
		s.Background(colorCanvasBg),
	)

	stSidebar = s.Of(
		s.Width(210),
		s.NoShrink(true),
		s.Height(s.Fill),
		s.Background(colorSidebarBg),
		s.BorderWidth(0, 1, 0, 0),
		s.BorderColor(colorDivider),
		s.Padding(0),
		s.Gap(0),
	)

	stSidebarTitleBarDrag = s.Of(
		s.Width(s.Fill),
		s.NoShrink(true),
	)

	stSidebarBody = s.Of(
		s.Width(s.Fill),
		s.Grow(1),
		s.MinHeight(0),
		s.Padding(0, 12, 16, 12),
		s.Gap(10),
	)

	stMainArea = s.Of(
		s.Grow(1),
		s.MinWidth(0),
		s.Height(s.Fill),
		s.Background(colorCanvasBg),
	)

	stMainDragBar = s.Of(
		s.Width(s.Fill),
		s.Height(28),
		s.NoShrink(true),
	)

	stHomeDragOverlay = s.Of(
		s.Position(s.Absolute),
		s.Top(0),
		s.Left(0),
		s.Right(0),
		s.Height(28),
	)

	stMappingDragOverlay = s.Of(
		s.Position(s.Absolute),
		s.Top(0),
		s.Left(0),
		s.Right(0),
		s.Height(20),
	)

	stPageScroll = s.Of(
		s.Grow(1),
		s.Width(s.Fill),
		s.MinWidth(0),
		s.MinHeight(0),
	)

	stPageContainer = s.Of(
		s.Width(s.Fill),
		s.Padding(10, 24, 28, 24),
		s.Gap(20),
	)

	// Section stack directly on canvas: quiet section header -> 8px gap -> ONE surface layer.
	stSection = s.Of(
		s.Width(s.Fill),
		s.MinWidth(0),
		s.Gap(8),
	)

	stSectionHeaderRow = s.Of(
		s.Width(s.Fill),
		s.MinWidth(0),
		s.MinHeight(28),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Gap(8),
		s.Padding(0, 2),
	)

	stCanvasSectionTitle = s.Of(
		s.FontSize(12),
		s.FontWeight(s.Semibold),
		s.TextColor(s.Palette.TextMuted),
	)

	stZoneHeader = s.Of(
		s.FontSize(11),
		s.FontWeight(s.Semibold),
		s.TextColor(s.Palette.TextMuted),
		s.LetterSpacing(0.4),
		s.Padding(0, 4),
	)

	// Single-layer white surface with whisper-quiet hairline border (for cards).
	stCard = s.Of(
		s.Width(s.Fill),
		s.MinWidth(0),
		s.Background(colorCardBg),
		s.BorderWidth(1),
		s.BorderColor(colorHairline),
		s.Radius(12),
		s.Padding(16),
		s.Gap(12),
	)

	// Single-layer grouped list surface (zero outer padding; hairline-divided rows inside).
	stSurfaceGroup = s.Of(
		s.Width(s.Fill),
		s.MinWidth(0),
		s.Background(colorCardBg),
		s.BorderWidth(1),
		s.BorderColor(colorHairline),
		s.Radius(12),
		s.Overflow(s.Clip),
		s.Gap(0),
	)

	// Subtle inset surface (strictly for recessed elements like waveform / step-control wells).
	stSubCard = s.Of(
		s.Width(s.Fill),
		s.MinWidth(0),
		s.Background(colorSubCardBg),
		s.BorderWidth(1),
		s.BorderColor(colorHairline),
		s.Radius(10),
		s.Padding(12),
		s.Gap(8),
	)

	// Interactive sidebar top connection status card (-> PageConnection).
	stSidebarStatusCard = s.Of(
		s.Width(s.Fill),
		s.MinWidth(0),
		s.Background(colorSubCardBg),
		s.BorderWidth(1),
		s.BorderColor(colorHairline),
		s.Radius(10),
		s.Padding(9, 10),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Gap(6),
		s.Cursor(s.CursorPointer),
		s.Pressed(s.Scale(0.985)),
	)

	stSidebarStatusCardHover = s.Of(
		s.Background(colorCardBg),
		s.BorderColor(colorKeycapBorder),
	)

	stSidebarStatusCardActive = s.Of(
		s.Background(colorAccentBg),
		s.BorderColor(colorAccentFg.Alpha(0.65)),
	)

	stNavItem = s.Of(
		s.Width(s.Fill),
		s.Padding(8, 10),
		s.Radius(8),
		s.Gap(9),
		s.Align(s.Center),
		s.Justify(s.Start),
		s.Cursor(s.CursorPointer),
	)

	stNavItemActive = s.Of(
		s.TextColor(s.Palette.AccentText),
	)

	stPageTitle = s.Of(
		s.FontSize(20),
		s.FontWeight(s.Bold),
		s.TextColor(s.Palette.Text),
	)

	stSectionTitle = s.Of(
		s.FontSize(13.5),
		s.FontWeight(s.Semibold),
		s.TextColor(s.Palette.Text),
	)

	stBodyText = s.Of(
		s.FontSize(13),
		s.TextColor(s.Palette.Text),
	)

	stMutedText = s.Of(
		s.FontSize(12),
		s.TextColor(s.Palette.TextMuted),
	)

	stSmallMuted = s.Of(
		s.FontSize(11),
		s.TextColor(s.Palette.TextMuted),
	)

	stMonoText = s.Of(
		s.Font("Menlo"),
		s.FontSize(12),
		s.TextColor(s.Palette.Text),
	)

	stMonoMuted = s.Of(
		s.Font("Menlo"),
		s.FontSize(11),
		s.TextColor(s.Palette.TextMuted),
	)

	stPillBase = s.Of(
		s.Padding(3, 8),
		s.Radius(999),
		s.FontSize(11),
		s.FontWeight(s.Semibold),
		s.NoWrap(true),
	)

	stPillSuccess = s.Of(stPillBase, s.Background(colorSuccessBg), s.TextColor(colorSuccessFg))
	stPillWarn    = s.Of(stPillBase, s.Background(colorWarnBg), s.TextColor(colorWarnFg))
	stPillDanger  = s.Of(stPillBase, s.Background(colorDangerBg), s.TextColor(colorDangerFg))
	stPillAccent  = s.Of(stPillBase, s.Background(colorAccentBg), s.TextColor(colorAccentFg))
	stPillOrange  = s.Of(stPillBase, s.Background(colorMiOrangeSoft), s.TextColor(colorMiOrange))
	stPillMuted   = s.Of(stPillBase, s.Background(colorMutedBg), s.TextColor(s.Palette.TextMuted))

	stBannerWarn = s.Of(
		s.Width(s.Fill),
		s.Background(colorWarnBg),
		s.BorderWidth(1),
		s.BorderColor(colorWarnFg.Alpha(0.3)),
		s.Radius(10),
		s.Padding(10, 14),
		s.Gap(10),
		s.Align(s.Center),
	)

	stBannerDanger = s.Of(
		s.Width(s.Fill),
		s.Background(colorDangerBg),
		s.BorderWidth(1),
		s.BorderColor(colorDangerFg.Alpha(0.35)),
		s.Radius(10),
		s.Padding(10, 14),
		s.Gap(10),
		s.Align(s.Center),
	)

	stChip = s.Of(
		s.Padding(5, 10),
		s.Radius(8),
		s.BorderWidth(1),
		s.BorderColor(colorHairline),
		s.Background(colorCardBg),
		s.FontSize(12),
		s.FontWeight(s.Medium),
		s.TextColor(s.Palette.Text),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	)

	stChipActive = s.Of(
		s.Background(colorAccentBg),
		s.BorderColor(colorAccentFg.Alpha(0.65)),
		s.TextColor(colorAccentFg),
		s.FontWeight(s.Semibold),
	)

	stSelectableRow = s.Of(
		s.Width(s.Fill),
		s.Padding(10, 12),
		s.Radius(9),
		s.BorderWidth(1),
		s.BorderColor(colorHairline),
		s.Background(colorSubCardBg),
		s.Gap(8),
		s.Align(s.Center),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	)

	stSelectableRowActive = s.Of(
		s.Background(colorAccentBg),
		s.BorderColor(colorAccentFg),
	)

	stTwoColGrid = s.Of(
		s.Width(s.Fill),
		s.Columns(s.Repeat(2, s.Fr(1))),
		s.Gap(16),
		s.Align(s.Start),
	)

	stFourColGrid = s.Of(
		s.Width(s.Fill),
		s.Columns(s.Repeat(4, s.Fr(1))),
		s.Gap(12),
	)

	// Studio pedestal & interactive 3D remote hotspots.
	stRemoteStudioStage = s.Of(
		s.NoShrink(true),
		s.Height(s.Fill),
		s.Background(colorStudioStage),
		s.Radius(16),
		s.Overflow(s.Clip),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Padding(12, 0),
	)

	stRemoteHotspot = s.Of(
		s.Position(s.Absolute),
		s.Background(s.Transparent),
		s.BorderWidth(2),
		s.BorderColor(s.Transparent),
		s.Cursor(s.CursorPointer),
		s.Hover(
			s.Background(colorRemoteSelected.Alpha(0.18)),
			s.BorderColor(colorRemoteSelected.Alpha(0.85)),
		),
	)

	stRemoteHotspotVoice = s.Of(
		s.Position(s.Absolute),
		s.Background(s.Transparent),
		s.BorderWidth(2),
		s.BorderColor(s.Transparent),
		s.Cursor(s.CursorPointer),
		s.Hover(
			s.Background(colorRemoteVoiceBorder.Alpha(0.24)),
			s.BorderColor(colorRemoteVoiceBorder),
		),
	)

	stRemoteHotspotSelected = s.Of(
		s.Background(colorRemoteSelected.Alpha(0.18)),
		s.BorderColor(colorRemoteSelected),
	)

	stRemoteHotspotPressed = s.Of(
		s.Background(colorRemotePressGlow.Alpha(0.45)),
		s.BorderColor(colorRemotePressGlow),
		s.BorderWidth(2.5),
	)

	// Button Mapping selected-row floating left accent pill (inset so it never clips card corners).
	stRowAccentWrap = s.Of(
		s.Position(s.Absolute),
		s.Left(4),
		s.Top(0),
		s.Bottom(0),
		s.Width(3),
		s.Justify(s.Center),
		s.Align(s.Center),
	)

	stRowAccentPill = s.Of(
		s.Width(3),
		s.Height(20),
		s.Radius(999),
	)

	// Button Mapping tactile keycap pills (equal-tier peer style shared by Single, Double, and Long).
	stKeycapPill = s.Of(
		s.MinHeight(30),
		s.Padding(5, 10, 5, 9),
		s.Radius(7),
		s.BorderWidth(1),
		s.BorderColor(colorKeycapBorder),
		s.Background(colorKeycapBg),
		s.Shadow(shadowKeycap),
		s.Gap(6),
		s.Align(s.Center),
		s.NoShrink(true),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(colorKeycapHoverBg)),
		s.Pressed(s.Scale(0.98)),
	)

	stKeycapGhost = s.Of(
		s.MinHeight(30),
		s.Padding(5, 10),
		s.Radius(7),
		s.BorderWidth(1),
		s.BorderStyle(s.Dashed),
		s.BorderColor(colorKeycapGhostBorder),
		s.Background(s.Transparent),
		s.Gap(5),
		s.Align(s.Center),
		s.NoShrink(true),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	)

	stHoldPill = s.Of(
		s.Padding(3, 7),
		s.Radius(6),
		s.Background(colorHoldPillBg),
		s.Gap(4),
		s.Align(s.Center),
		s.NoShrink(true),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	)

	stRowPlusBtn = s.Of(
		s.Width(28),
		s.Height(28),
		s.Radius(999),
		s.Background(s.Transparent),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.NoShrink(true),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.Pressed(s.Scale(0.95)),
	)

	stMetricValue = s.Of(
		s.FontSize(22),
		s.FontWeight(s.Bold),
		s.TextColor(s.Palette.Text),
	)

	stWrapRow = s.Of(
		s.Width(s.Fill),
		s.Gap(8),
		s.Wrap(true),
		s.Align(s.Center),
	)

	stDotBase = s.Of(
		s.Width(8),
		s.Height(8),
		s.Radius(999),
		s.NoShrink(true),
	)

	stIconButton = s.Of(
		s.Width(28),
		s.Height(28),
		s.Radius(7),
		s.BorderWidth(1),
		s.BorderColor(colorHairline),
		s.Background(colorCardBg),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.NoShrink(true),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	)

	stIconButtonDanger = s.Of(
		stIconButton,
		s.Hover(s.Background(colorDangerBg), s.BorderColor(colorDangerFg.Alpha(0.45))),
	)

	stActionChipBtn = s.Of(
		s.Padding(5, 10),
		s.Radius(7),
		s.BorderWidth(1),
		s.BorderColor(colorHairline),
		s.Background(colorCardBg),
		s.Gap(6),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.NoShrink(true),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	)

	stActionPrimaryBtn = s.Of(
		s.Padding(5, 11),
		s.Radius(7),
		s.BorderWidth(1),
		s.BorderColor(colorAccentFg),
		s.Background(colorAccentFg),
		s.Gap(6),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.NoShrink(true),
		s.Cursor(s.CursorPointer),
	)

	stLinkGhost = s.Of(
		s.Padding(4, 7),
		s.Radius(6),
		s.Background(s.Transparent),
		s.Gap(3),
		s.Align(s.Center),
		s.NoShrink(true),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	)
)

// insetDivider renders a whisper-quiet 1px hairline inside a single-layer grouped surface.
func insetDivider(leftInset float32) {
	ui.Box().Style(s.Width(s.Fill), s.Padding(0, 14, 0, leftInset)).Children(func() {
		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(colorDivider))
	})
}
