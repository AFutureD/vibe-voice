# 正式发版与自动更新指南（Release & Auto-Updates）

> 相关文档：[README (English)](../README.md) · [简体中文 README](../README.zh-CN.md) · [技术架构指南](architecture.md) · [CHANGELOG](../CHANGELOG.md)

本文档说明 **Xiaomi Remote**（macOS `darwin/arm64`）的完整正式发版流水线、一次性密钥与证书配置、日常发版步骤、产物校验方式及常见问题排查。

---

## 1. 架构概览

项目采用 **MyGo 内置打包上传工具（`go tool mygo build -upload`）+ GitHub Actions（[`.github/workflows/release.yml`](../.github/workflows/release.yml)）** 实现端到端全自动 macOS 发版与 Sparkle 风格应用内自动更新：

```text
Push tag v<version>
  │
  ▼
[prepare-release] (ubuntu-latest)
  ├─ 校验 tag == v<mygo.json .version>
  ├─ 校验 CHANGELOG.md 存在 ## <version> 章节
  └─ 创建 GitHub Draft Release
  │
  ▼
[build-macos] (macos-latest, arm64)
  ├─ 原生模块检查 + mygo vet + go test -race
  ├─ 导入 Developer ID .p12 证书到临时 Keychain + 配置 notarytool (.p8)
  ├─ go tool mygo build -platform darwin/arm64 -sign "$SIGNING_IDENTITY" -upload
  │    ├─ 编译 Go + Swift 原生模块 (modules/ble, modules/macos, modules/stage3d)
  │    ├─ Developer ID 签名 + Apple 公证 (Notarization) + Staple 票据
  │    ├─ 生成 .dmg / .tar.gz / 最近 3 版 bsdiff .delta 增量补丁
  │    ├─ 使用 MYGO_UPDATER_PRIVATE_KEY 计算 Ed25519 signature & signature2
  │    └─ 生成并上传 update-darwin-arm64.json / install.sh / SHA256SUMS 至 Draft Release
  └─ 本地安全复核：codesign --verify / spctl --assess / xcrun stapler validate
  │
  ▼
[publish] (ubuntu-latest)
  └─ 自动取消 Draft 正式发布（tag 含 "-" 时自动标记为 Prerelease）
```

### 应用内自动更新机制

- **配置来源（[`mygo.json`](../mygo.json)）**：
  - `identifier`: `app.huanan.vibevoice`（macOS Bundle ID，绑定 TCC 权限与更新签名）
  - `slug`: `xiaomi-remote`（发版产物文件名前缀）
  - `updates.github`: `AFutureD/vibe-voice`（更新源为 GitHub Releases）
  - `updates.tagPrefix`: `v`
  - `updates.deltas`: `3`（为最近 3 个已发布版本自动生成 bsdiff 增量补丁）
  - `updates.publicKey`: 嵌入客户端二进制的 Ed25519 公钥，用于验证更新清单与安装包
- **客户端集成（[`main.go`](../main.go) / [`tray.go`](../tray.go)）**：
  - 通过 `github.com/egoist/mygo/plugins/updater` 启用 Sparkle 风格应用内更新弹窗（支持渲染 `CHANGELOG.md` Markdown 更新日志、展示下载进度与重启更新）。
  - 用户可在应用菜单栏 **Xiaomi Remote → Check for Updates…**、系统托盘菜单 **Check for Updates… / 检查更新…** 或 **Settings** 页面手动触发检查或切换自动检查。
  - 更新下载优先使用 bsdiff 增量补丁（`.delta`），基线不匹配或不可用时自动回退至全量 `.tar.gz`。
  - 严格校验 **Ed25519 `signature2`**：签名覆盖结构化声明 `mygo-update-file-2`（绑定 `app` Bundle ID、`kind` 文件类型、`target` 平台、`version` 目标版本、`from` 增量基线版本及 `sha256` 摘要），防止降级、跨平台或跨应用替换攻击。
  - 启动安全回滚：应用就绪后调用 `mygo.Updater.ConfirmStart()` 确认升级成功；若新版本首次启动即崩溃，下次启动将自动回滚至上一可用版本，并通过 `mygo.Updater.RolledBack()` 记录日志。

---

## 2. 一次性前置配置（GitHub Secrets 清单）

正式发版前，需在 GitHub 仓库的 **Settings → Secrets and variables → Actions**（或通过 `gh secret set`）配置以下 Secrets：

| Secret 名称 | 必填 | 用途 |
| --- | :---: | --- |
| `MYGO_UPDATER_PRIVATE_KEY` | 是 | MyGo 更新器 Ed25519 私钥（`mygo-update.key` 内容），与 `mygo.json` 中 `updates.publicKey` 配对 |
| `MACOS_CERTIFICATE` | 是 | Base64 编码的 `Developer ID Application` 证书（`.p12` 文件，含私钥） |
| `MACOS_CERTIFICATE_PASSWORD` | 是 | 导出 `.p12` 文件时设置的保护密码 |
| `APPLE_API_KEY_P8` | 是 | App Store Connect API 私钥（`.p8` 原文 PEM 或 Base64 编码），供 `xcrun notarytool` 使用 |
| `APPLE_API_KEY_ID` | 是 | App Store Connect API Key ID（如 `ABC123DEF4`） |
| `APPLE_API_ISSUER_ID` | 是 | App Store Connect API Issuer ID（UUID 格式） |
| `MACOS_SIGNING_IDENTITY` | 否 | 显式指定签名身份全名（如 `Developer ID Application: Example Name (TEAMID1234)`）；留空时 CI 自动从 `.p12` 中匹配 |

> [!CAUTION]
> 切勿将任何 `.key`、`.p12`、`.p8` 文件、密码或真实凭据提交到 Git 仓库或写入文档。

### 2.1 生成并配置 `MYGO_UPDATER_PRIVATE_KEY`

1. 生成 Ed25519 密钥对（如仓库已配置好公钥则无需重新生成）：
   ```bash
   go tool mygo keygen
   ```
   默认输出目录为 `~/Library/Application Support/mygo/update-keys/`，包含：
   - `mygo-update.pub`：公钥，将其内容填入 `mygo.json` 的 `updates.publicKey` 字段（公钥可安全提交到仓库）。
   - `mygo-update.key`：私钥，**严禁提交到仓库**。
2. 上传私钥到 GitHub Secrets：
   ```bash
   gh secret set MYGO_UPDATER_PRIVATE_KEY < "$HOME/Library/Application Support/mygo/update-keys/mygo-update.key"
   ```
3. **备份提醒与丢失影响**：
   - 务必将 `mygo-update.key` 妥善备份到密码管理器（如 1Password）或离线加密介质。
   - **丢失后果**：所有已安装版本均只信任嵌入二进制中的 `updates.publicKey`；一旦私钥丢失并更换新密钥对，存量用户将永久无法通过应用内自动更新升级，只能手动重新下载新版 `.dmg` 覆盖安装。

### 2.2 导出并配置 `MACOS_CERTIFICATE` & `MACOS_CERTIFICATE_PASSWORD`

1. 在 [Apple Developer Portal](https://developer.apple.com/account/resources/certificates/list) 创建并下载 **Developer ID Application** 证书，双击导入本机 **Keychain Access（钥匙串访问）**。
2. 在 Keychain Access → **My Certificates** 中找到 `Developer ID Application: ...`，展开确认下方包含对应私钥后，右键导出为 `.p12` 文件（例如 `certificate.p12`），并设置强导出密码。
3. 将 `.p12` 编码为 Base64 并上传 Secrets（上传后请删除临时 `.p12` 文件）：
   ```bash
   base64 -i certificate.p12 | tr -d '\n' | gh secret set MACOS_CERTIFICATE
   gh secret set MACOS_CERTIFICATE_PASSWORD
   rm -f certificate.p12
   ```
4. （可选）如果 `.p12` 内包含多张代码签名证书，可额外设置 `MACOS_SIGNING_IDENTITY` 精确指定身份：
   ```bash
   gh secret set MACOS_SIGNING_IDENTITY --body "Developer ID Application: Your Name (YOURTEAMID)"
   ```
   未设置时，`release.yml` 会自动从导入的 `.p12` 临时 Keychain 中提取第一个 `Developer ID Application:` 身份。

### 2.3 创建并配置 Apple 公证凭据（`APPLE_API_KEY_*`）

1. 登录 [App Store Connect](https://appstoreconnect.apple.com/) → **Users and Access** → **Integrations** → **App Store Connect API** → **Team Keys**。
2. 点击 **+** 生成新密钥（建议角色选 `Developer` 或具有公证权限的角色），记录页面上的 **Issuer ID** 与 **Key ID**，并下载一次性 `.p8` 私钥文件（`AuthKey_<KEY_ID>.p8`）。
3. 上传至 GitHub Secrets（`release.yml` 同时兼容 `.p8` 原文 PEM 和 Base64 编码）：
   ```bash
   # 方式 A：直接上传 .p8 原文 PEM
   gh secret set APPLE_API_KEY_P8 < AuthKey_XXXXXXXXXX.p8

   # 方式 B：或上传 Base64 编码内容（两者 CI 均自动识别）
   # base64 -i AuthKey_XXXXXXXXXX.p8 | tr -d '\n' | gh secret set APPLE_API_KEY_P8

   gh secret set APPLE_API_KEY_ID --body "YOUR_KEY_ID"
   gh secret set APPLE_API_ISSUER_ID --body "00000000-0000-0000-0000-000000000000"
   ```
4. 妥善备份 `.p8` 文件后，删除工作目录下的临时副本。

---

## 3. 日常发版步骤（Standard Release & Prerelease）

### 步骤 1：更新 `mygo.json` 版本号

编辑 [`mygo.json`](../mygo.json)，更新 `"version"` 字段（不含 `v` 前缀，遵循 SemVer）：

- 正式版示例：`"version": "0.2.0"`
- 预发布版示例：`"version": "0.2.0-beta.1"` 或 `"version": "0.2.0-rc.1"`

### 步骤 2：在 `CHANGELOG.md` 顶部添加匹配章节

编辑 [`CHANGELOG.md`](../CHANGELOG.md)，在顶部插入与 `mygo.json` 完全一致的二级标题 `## <version>`（也兼容 `## [<version>]` 或后接日期如 `## 0.2.0 - 2026-05-01`）：

```markdown
## 0.2.0

### Added
- ...

### Fixed
- ...
```

> [!IMPORTANT]
> - `mygo build` 会自动提取 `CHANGELOG.md` 中该版本的 Markdown 内容并写入 `update-darwin-arm64.json` 的 `notes` 字段，**应用内更新弹窗会直接向用户渲染这段变更日志**，请保持措辞清晰、面向用户。
> - 如果 `CHANGELOG.md` 中缺少对应的 `## <version>` 标题，CI 的 `prepare-release` 阶段会直接报错拦截，中止发版。

### 步骤 3：本地预检

推送前在本地 macOS 环境运行与 [`.github/workflows/release.yml`](../.github/workflows/release.yml) 一致的完整检查：

```bash
go tool mygo native check ./modules/ble
go tool mygo native check ./modules/macos
go tool mygo native check ./modules/stage3d
go tool mygo vet .
CGO_ENABLED=0 go test -race -count=1 ./...
```

### 步骤 4：提交、推送 `main` 并推送 Annotated Tag 触发 CI

#### 正式版（Standard Release）

```bash
git add mygo.json CHANGELOG.md
git commit -m "Release v0.2.0"
git push origin main

git tag -a v0.2.0 -m "Release v0.2.0"
git push origin v0.2.0
```

#### 预发布版（Prerelease）

版本号包含连字符 `-`（如 `0.2.0-beta.1`）时，推送对应的 annotated tag `v0.2.0-beta.1`：

```bash
git add mygo.json CHANGELOG.md
git commit -m "Release v0.2.0-beta.1"
git push origin main

git tag -a v0.2.0-beta.1 -m "Release v0.2.0-beta.1"
git push origin v0.2.0-beta.1
```

`release.yml` 的 `publish` 阶段会自动检测 `$GITHUB_REF_NAME == *-*`，为该 Release 添加 `--prerelease` 标记：
- 不会覆盖 GitHub 的 `releases/latest` 指针；
- 面向稳定频道的正式版客户端不会误升级到预发布版本。

---

## 4. CI 流水线阶段说明

发版流水线（[`.github/workflows/release.yml`](../.github/workflows/release.yml)）仅在推送 `v*` 标签时触发（`main` 分支常规推送不触发 CI），由 3 个顺序 Job 组成：

### 4.1 `prepare-release`（Validate tag & create draft release）

- **运行环境**：`ubuntu-latest`
- **关键动作**：
  1. 读取 `mygo.json` 的 `.version`，校验 `GITHUB_REF_NAME` 必须等于 `v${version}`。
  2. 检查 `CHANGELOG.md` 存在且匹配正则 `^## (\[)?${version_re}(\])?( |$)`。
  3. 若尚无对应 Release，调用 `gh release create "$GITHUB_REF_NAME" --draft --verify-tag --title "$GITHUB_REF_NAME" --generate-notes` 创建草稿 Release（保证后续上传完成前不对用户可见）。

### 4.2 `build-macos`（Build, sign, notarize & upload (macOS arm64)）

- **运行环境**：`macos-latest`（`needs: prepare-release`，`timeout-minutes: 45`）
- **关键动作**：
  1. **Verify toolchain, native modules & tests**：打印 `go` / `xcodebuild` / `swift` 版本，运行 `mygo native check ./modules/ble`、`mygo native check ./modules/macos`、`mygo native check ./modules/stage3d`、`mygo vet .` 与 `CGO_ENABLED=0 go test -race -count=1 ./...`。
  2. **Import Developer ID certificate & configure Apple notarization**：
     - 校验 6 个必填 Secrets 均非空；
     - 在 `$RUNNER_TEMP/signing.keychain-db` 创建随机密码临时 Keychain 并设为默认，导入 `.p12` 并执行 `security set-key-partition-list -S apple-tool:,apple:` 防止非交互签名弹窗卡死；
     - 确定 `SIGNING_IDENTITY`（优先使用 `MACOS_SIGNING_IDENTITY`，否则自动解析 `Developer ID Application:`）；
     - 写入临时 `.p8` 文件（兼容 PEM 原文或 Base64），执行 `xcrun notarytool store-credentials notary` 存入临时 Keychain，随后立即删除明文 `.p12` / `.p8`；
     - 用 `jq` 将 `.macos.notarize = {keychainProfile: "notary", keychain: $kc}` 临时注入工作区 `mygo.json`。
  3. **Build, sign, notarize & upload macOS arm64 release**：
     - 执行 `go tool mygo build -platform darwin/arm64 -sign "$SIGNING_IDENTITY" -upload`；
     - 自动完成构建、代码签名、提交 Apple 公证并等待通过、装订公证票据（Staple）、打包 `.dmg` 与 `.tar.gz`、生成 `.delta` 增量补丁、计算 Ed25519 签名，并将全部产物上传至 Draft Release。
  4. **Verify code signature, Gatekeeper & stapled notarization tickets**：
     - `codesign --verify --deep --strict --verbose=2 "build/darwin-arm64/Xiaomi Remote.app"`
     - `spctl --assess --type execute --verbose=4 "build/darwin-arm64/Xiaomi Remote.app"`
     - `xcrun stapler validate "build/darwin-arm64/Xiaomi Remote.app"`
     - `xcrun stapler validate build/darwin-arm64/*.dmg`

### 4.3 `publish`（Publish GitHub Release）

- **运行环境**：`ubuntu-latest`（`needs: build-macos`）
- **关键动作**：
  - 仅在 `build-macos` 全部签名/公证/校验成功后执行 `gh release edit "$GITHUB_REF_NAME" --draft=false`（tag 含 `-` 时自动附加 `--prerelease`），将 Draft Release 正式公开。

---

## 5. 发版产物清单与验证方式

### 5.1 产物清单

每次正式发版会在 GitHub Release 中生成以下 5 类标准产物（以及从第 2 个版本起自动生成的 `.delta` 增量包）：

| 文件名 | 说明 |
| --- | --- |
| `xiaomi-remote-<ver>-arm64.dmg` | 经 Developer ID 签名、Apple 公证并 Staple 票据的 macOS 安装镜像，面向首次安装用户 |
| `xiaomi-remote-<ver>-darwin-arm64.tar.gz` | 应用内自动更新全量归档包（内含签名与公证后的 `Xiaomi Remote.app`） |
| `xiaomi-remote-<prev>-to-<ver>-darwin-arm64.delta` | bsdiff 增量更新补丁（最多针对最近 `updates.deltas: 3` 个历史版本自动生成；首个版本无历史基线故不生成） |
| `update-darwin-arm64.json` | 应用内自动更新清单，包含 `version`、`notes`、`date`、`url`、`size`、`signature`、`signature2` 及增量清单 `deltas` |
| `install.sh` | MyGo 生成的一键命令行安装脚本 |
| `SHA256SUMS` | 本次发版各产物的 SHA-256 校验和列表 |

### 5.2 发版后验证方式

1. **查看 Release 状态与资产完整性**：
   ```bash
   gh release view v0.2.0 --repo AFutureD/vibe-voice
   ```
   确认状态为正式发布（非 Draft；预发布版应标记为 Prerelease）且产物齐全。

2. **验证在线更新清单 `update-darwin-arm64.json`**：
   ```bash
   curl -fsSL https://github.com/AFutureD/vibe-voice/releases/latest/download/update-darwin-arm64.json | jq .
   ```
   检查以下关键字段：
   - `version` 与本次发版版本号一致；
   - `notes` 正确包含 `CHANGELOG.md` 中该版本的 Markdown 内容；
   - `url` 指向对应版本的 `xiaomi-remote-<ver>-darwin-arm64.tar.gz`；
   - `signature` 与 `signature2` 均非空；
   - 从第二个正式版起，确认 `deltas` 数组（如有）指向正确的 `.delta` 文件及对应 `signature2`。

3. **抽检 DMG 校验和与本机 Gatekeeper 信任状态**：
   ```bash
   # 校验 SHA256
   shasum -a 256 -c SHA256SUMS --ignore-missing

   # 校验 DMG 公证票据
   xcrun stapler validate xiaomi-remote-0.2.0-arm64.dmg

   # 挂载后校验 .app 签名与 Gatekeeper
   codesign --verify --deep --strict --verbose=2 "/Applications/Xiaomi Remote.app"
   spctl --assess --type execute --verbose=4 "/Applications/Xiaomi Remote.app"
   xcrun stapler validate "/Applications/Xiaomi Remote.app"
   ```

4. **实测应用内自动更新**：
   在安装了上一正式版本的 macOS 设备上启动 **Xiaomi Remote**，点击菜单栏 **Check for Updates… / 检查更新…**，确认弹出更新日志窗口、顺利完成下载校验与重启升级，且升级后版本显示正确、权限无需重新授予。

---

## 6. 本地签名构建与常见问题排查

### 6.1 本地签名构建（避免 TCC 权限失效）

> [!IMPORTANT]
> **强制规则：本地开发编译 `.app` 严禁使用 ad-hoc 签名（不要省略 `-sign`，也不要使用 `-sign "-"`）。**

在 macOS 上，以下两种签名方式都会导致 **蓝牙（Bluetooth）**、**输入监控（Input Monitoring）**、**辅助功能（Accessibility）** 与 **麦克风（Microphone）** 等 TCC 权限失效，迫使用户反复重新授权：

1. **使用 ad-hoc 签名（改变 CDHash）**：省略 `-sign`（`mygo build` 默认回退为 `-sign "-"`）时没有固定证书身份，每次重新编译都会产生新的 CDHash，macOS TCC 子系统会将其判定为全新二进制并丢弃原有授权。
2. **混用不同类型的证书（改变 Designated Requirement）**：例如本机 `/Applications/Xiaomi Remote.app` 已使用 `Developer ID Application` 证书签名并完成 TCC 授权，若本地开发构建改用 `Apple Development` 证书签名，两者的 Designated Requirement 不一致，TCC 同样会拒绝沿用既有权限。

因此，本地构建请优先使用与正式发版一致的 `Developer ID Application` 证书（或本机唯一固定且已授权的同一张证书）：

```bash
# 1. 查看本机钥匙串中可用的代码签名身份（输出包含 40 位 SHA-1 指纹与证书名称）
security find-identity -v -p codesigning

# 2. 使用与正式版一致的 Developer ID Application 证书构建（跳过 DMG 与公证以加快本地迭代）
go tool mygo build -platform darwin/arm64 -skip-dmg -skip-notarize \
  -sign "Developer ID Application: Your Name (TEAMID)"
```

- **钥匙串中存在多张同名（相同 CN）证书时**：直接传入 `security find-identity -v -p codesigning` 输出中对应证书的 40 位 SHA-1 指纹，避免 `codesign` 报歧义错误：
  ```bash
  go tool mygo build -platform darwin/arm64 -skip-dmg -skip-notarize -sign "<SHA1>"
  ```
- **手动重签与签名校验**：如需对已生成的 `build/darwin-arm64/Xiaomi Remote.app` 重新签名或验证签名完整性：
  ```bash
  # 手动使用真实证书或 SHA-1 指纹重签
  codesign --force --deep --options runtime --timestamp \
    --sign "<IDENTITY_OR_SHA1>" "build/darwin-arm64/Xiaomi Remote.app"

  # 严格校验签名有效性
  codesign --verify --deep --strict --verbose=2 "build/darwin-arm64/Xiaomi Remote.app"
  ```

构建产物位于 `build/darwin-arm64/Xiaomi Remote.app`。始终使用同一张真实证书签名后，反复重新编译并覆盖运行即可保持 TCC 授权稳定不失效。

### 6.2 常见问题排查

#### Q1：为什么不能随意修改 `mygo.json` 中的 `identifier`（Bundle ID）？

当前 Bundle ID 固定为 `app.huanan.vibevoice`，它同时承担两项关键绑定：
1. **更新签名强绑定**：MyGo 的 `signature2` 签名对象（`mygo-update-file-2`）显式包含 `app <identifier>` 字段。若修改 `identifier`，已安装旧版客户端在校验 `signature2` 时会直接拒绝更新（报错 `the update is not signed with the app's key...`）。
2. **macOS 系统状态绑定**：TCC 权限记录、应用偏好及用户数据目录均关联 Bundle ID，变更后用户原有授权将全部失效。

因此发布上线后，**严禁随意更改 `mygo.json` 中的 `identifier`**。

#### Q2：`prepare-release` 报错提示 `CHANGELOG.md` 或 `mygo.json` 版本不匹配

典型报错：
- `Tag v0.2.0 does not match mygo.json version v0.1.0`
- `CHANGELOG.md is missing a section for 0.2.0 (expected '## 0.2.0' or '## [0.2.0]')`

**解决方法**：
1. 修正 `mygo.json` 的 `"version"` 或在 `CHANGELOG.md` 补全 `## <version>` 章节，提交并推送至 `main`。
2. 删除本地及远端旧 tag（如果已生成未发布的 Draft Release，一并清理后重打）：
   ```bash
   gh release delete v0.2.0 --repo AFutureD/vibe-voice --yes 2>/dev/null || true
   git tag -d v0.2.0
   git push origin :refs/tags/v0.2.0
   git tag -a v0.2.0 -m "Release v0.2.0"
   git push origin v0.2.0
   ```

#### Q3：Apple `Developer ID Application` 证书到期或需要轮换怎么办？

1. 在 Apple Developer Portal 签发新的 `Developer ID Application` 证书并导出 `.p12`。
2. 重新更新 GitHub Secrets：`MACOS_CERTIFICATE`、`MACOS_CERTIFICATE_PASSWORD`（如设置了 `MACOS_SIGNING_IDENTITY` 且名称变化，一并更新）。
3. **不需要更换 `MYGO_UPDATER_PRIVATE_KEY`**：Apple 代码签名证书与 MyGo 更新 Ed25519 密钥相互独立；只要 `identifier` 与 `MYGO_UPDATER_PRIVATE_KEY` 保持不变，旧证书签名的存量用户仍可无缝自动升级至新证书签名的版本。

#### Q4：CI 提示缺少 Secrets 或 `.p8` / `.p12` 解析失败

- `Missing required GitHub Secrets: ...`：核对第 2 节中的 6 个必填 Secret 名称拼写（区分大小写），以及是否配置在仓库级 Actions Secrets（而非未被引用的 Environment Secrets）。
- `APPLE_API_KEY_P8 did not decode to a valid PEM private key`：确认上传的是完整 `.p8` 文件内容（含 `-----BEGIN PRIVATE KEY-----` 与 `-----END PRIVATE KEY-----`），或对其整体进行单行 Base64 编码，避免复制截断。
- `No 'Developer ID Application' identity found in imported .p12 certificate`：确认导出 `.p12` 时选择的是 **Developer ID Application**（而非 `Apple Development` 或仅导出了公钥证书而未包含私钥）。

#### Q5：Apple 公证（`notarytool`）失败如何定位原因？

1. 在 GitHub Actions `build-macos` 日志中找到 Apple 返回的 Submission ID。
2. 如需排查详细拒绝项，可在本地配置好同一 App Store Connect API Key 后查询公证日志：
   ```bash
   xcrun notarytool log <SUBMISSION_ID> \
     --key AuthKey_XXXXXXXXXX.p8 \
     --key-id YOUR_KEY_ID \
     --issuer 00000000-0000-0000-0000-000000000000
   ```
   常见原因包括：Apple Developer 协议需要账号持有人重新同意、API Key 被吊销或权限不足、嵌套动态库未开启 Hardened Runtime 签名。

#### Q6：为什么本次 Release 没有生成 `.delta` 增量补丁？

- 首个正式版本（如 `v0.1.0`）没有历史已发布版本，不会生成 `.delta`。
- `mygo.json` 配置了 `"deltas": 3`，仅针对最近 3 个已发布版本生成增量补丁；若历史版本过旧或生成的 `.delta` 体积收益不足，客户端会自动安全回退到全量 `.tar.gz` 更新，不影响升级成功率。
