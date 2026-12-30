# AGENTS.md

Project-level guide for coding agents working on **Xiaomi Remote** (`darwin/arm64`, MyGo 1.0 + Go 1.27 + Swift native modules).

## Mandatory Local macOS Build & Signing Rule

- **NEVER use ad-hoc signing** for local `.app` builds — do **not** pass `-sign "-"` and do **not** run bare `go tool mygo build` without `-sign`.
- Ad-hoc signing changes the CDHash on every rebuild and breaks macOS TCC permissions (Bluetooth, Input Monitoring, Accessibility, Microphone). Switching certificate types (e.g., `Apple Development` vs. an already-authorized `Developer ID Application` install) also changes the Designated Requirement and invalidates existing grants.
- Always sign local `.app` builds with the machine's matching `Developer ID Application` certificate (or the 40-char SHA-1 hash from `security find-identity -v -p codesigning` when duplicate CN entries exist in the keychain):

```bash
# List local code signing identities (prefer the 40-char SHA-1 if duplicate CNs exist)
security find-identity -v -p codesigning

# Fast local macOS .app build (skip DMG & notarization; always pass a real -sign identity)
go tool mygo build -platform darwin/arm64 -skip-dmg -skip-notarize -sign "<IDENTITY_OR_SHA1>"

# Verify signature before launching or installing
codesign --verify --deep --strict --verbose=2 "build/darwin-arm64/Xiaomi Remote.app"
```

- If an `.app` bundle needs manual re-signing:
  `codesign --force --deep --options runtime --timestamp --sign "<IDENTITY_OR_SHA1>" "build/darwin-arm64/Xiaomi Remote.app"`

## Standard Verification Commands

Run these checks after code changes (set `MYGO_SWIFT_FLAGS=--disable-sandbox` in sandboxed environments):

```bash
MYGO_SWIFT_FLAGS=--disable-sandbox go tool mygo native check ./modules/ble
MYGO_SWIFT_FLAGS=--disable-sandbox go tool mygo native check ./modules/macos
MYGO_SWIFT_FLAGS=--disable-sandbox go tool mygo native check ./modules/stage3d
go tool mygo vet .
CGO_ENABLED=0 go test -race -count=1 ./...
```

## Security & Release Hygiene

- **Never** commit, hardcode, or print private keys (`.key`, `.p12`, `.p8`), passwords, signing credentials, or personal certificate identifiers in code, docs, or logs; always use generic placeholders (e.g., `"Developer ID Application: Your Name (TEAMID)"`, `<SHA1>`).
- Do **not** modify `identifier` (`app.huanan.vibevoice`) in `mygo.json` — macOS TCC grants and `signature2` auto-update verification both bind to it.
