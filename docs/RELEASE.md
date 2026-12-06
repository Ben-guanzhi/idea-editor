# Release build (Windows x64, green zip)

Produces `dist-release/idea-editor-<version>-win64.zip` from a **tagged
commit**, not from the working tree, so the artifact always matches a release.

## Prerequisites

- `wails3` on PATH (`%GOPATH%\bin`), Node.js 20+, npm
- The tag you are releasing must exist (`git tag --list`)

## Steps

```powershell
# 1. Build from the tag in a throwaway worktree (never the working tree)
$ver = "v0.1.0"
$wt  = Join-Path $env:TEMP "ie-release-$([guid]::NewGuid().ToString('N').Substring(0,8))"
git worktree add --detach $wt $ver

# 2. Frontend first: main.go embeds frontend/dist via //go:embed
Push-Location "$wt/frontend"
npm ci
npm run build
Pop-Location

# 3. Production build
Push-Location $wt
wails3 task build          # -> bin/idea-editor.exe
Pop-Location

# 4. Stage
$stage = Join-Path $env:TEMP "idea-editor-$($ver.TrimStart('v'))-win64"
New-Item -ItemType Directory -Path $stage -Force | Out-Null
Copy-Item "$wt/bin/idea-editor.exe", "$wt/LICENSE", "$wt/NOTICE", `
          "$wt/CHANGELOG.md", "$wt/README.md" $stage
# write RELEASE-NOTES.txt by hand (runtime requirements, known limits)

# 5. Checksums, then zip
$lines = Get-ChildItem $stage -File | Sort-Object Name | ForEach-Object {
  "$((Get-FileHash $_.FullName -Algorithm SHA256).Hash.ToLower())  $($_.Name)"
}
$lines -join "`n" | Set-Content "$stage/SHA256SUMS.txt" -Encoding ASCII -NoNewline

New-Item -ItemType Directory -Path dist-release -Force | Out-Null
Compress-Archive -Path "$stage/*" `
  -DestinationPath "dist-release/idea-editor-$($ver.TrimStart('v'))-win64.zip" -CompressionLevel Optimal

# 6. Verify: extract elsewhere, re-hash every file, launch the exe once
# 7. Clean up
git worktree remove --force $wt
```

## NSIS installer (built and verified 2026-12-06)

The wails scaffold ships `windows:create:nsis:installer`; it only needs
`makensis` on PATH. `signtool` is not needed for an unsigned build.

```powershell
# Portable NSIS (no system install): the official SourceForge host returns a
# captcha page for automated downloads, so use the npmmirror mirror of
# electron-builder's binaries, which carries the same official zip.
$tmp = Join-Path $env:TEMP "nsis-portable"
Invoke-WebRequest -Uri "https://registry.npmmirror.com/-/binary/electron-builder-binaries/nsis-3.0.5.0/nsis-3.0.5.0.zip" `
  -OutFile "$tmp\nsis.zip" -UseBasicParsing
Expand-Archive "$tmp\nsis.zip" -DestinationPath "$tmp\bin"
# makensis.exe lands under ...\nsis\makensis.exe
$env:Path = (Get-ChildItem "$tmp\bin" -Recurse -Filter makensis.exe | Split-Path) + ";" + $env:Path

# Then, from the tagged worktree (same frontend-first order as the zip):
wails3 task build
wails3 task windows:create:nsis:installer
# -> bin/idea-editor-amd64-installer.exe
```

Notes learned the hard way:

- The task name needs the platform prefix: `windows:create:nsis:installer`
  (plain `create:nsis:installer` reports "does not exist").
- `nsis-3.13-setup.exe` from SourceForge downloads as a ~139 KB HTML captcha
  page, not a PE. Check the first two bytes (`MZ`) before trusting a download.
- The npmmirror zip is NSIS **3.0.5.0**, not 3.13. `project.nsi` only uses
  MUI2 macros, so 3.0.5.0 builds it fine.

### Installer verification (all actually run)

| Check | Method | Result |
|---|---|---|
| Real GUI executable | first bytes `MZ`, PE subsystem at `0x5C` | PE, subsystem 2 |
| Silent install | `installer.exe /S /D=<temp>` | exit 0, dir contains `idea-editor.exe` + `uninstall.exe` |
| Installed app runs | start exe, wait 5 s, read `MainWindowHandle` | window created |
| Silent uninstall | `uninstall.exe /S` | exit 0, install dir removed |
| WebView2 bundled | check `build/windows/nsis/MicrosoftEdgeWebview2Setup.exe` | present, 1.8 MB, embedded by the installer |

Default install location is `%LOCALAPPDATA%\Programs\idea-editor` (per-user, no
admin rights needed). Uninstall does not touch user data under
`%APPDATA%\idea-editor\`.

## Verify a release (what was checked for v0.1.0)

| Check | How | Result |
|---|---|---|
| PE subsystem is GUI | read offset `0x3C` → PE header + `0x5C` == 2 | 2 (no console window) |
| Zip extracts cleanly | `Expand-Archive` to a temp dir | 7 files |
| Every file matches SHA256SUMS.txt | recompute all hashes | all OK |
| The exe actually runs | start it, wait 5 s, check `MainWindowHandle` | window created, then killed |

## Not done (by decision, 2026-12-06)

- **No code signing.** `signtool` is not installed and no certificate exists;
  SmartScreen will warn on first run. RELEASE-NOTES.txt says so. The installer
  is otherwise complete and its `windows:sign:installer` counterpart is ready
  for when a certificate exists.
- **No MSIX.** Needs `wails3 tool msix-install-tools` plus a certificate.
- **Windows x64 only.** `build/darwin`, `build/linux`, `build/ios`,
  `build/android` targets exist but were not built or verified.

## Artifacts for v0.1.0

| File | Size | Notes |
|---|---|---|
| `idea-editor-0.1.0-win64.zip` | 5.8 MB | green build, exe + docs + SHA256SUMS |
| `idea-editor-0.1.0-win64-installer.exe` | 7.2 MB | NSIS, embeds WebView2 bootstrapper |

Both live in `dist-release/`, which is gitignored (binaries do not belong in
history). Installer SHA256:
`4717fc54e196d970789e12d594292f84926bb598ad173515191444f8c7541a1c`
