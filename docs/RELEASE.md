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

## Verify a release (what was checked for v0.1.0)

| Check | How | Result |
|---|---|---|
| PE subsystem is GUI | read offset `0x3C` → PE header + `0x5C` == 2 | 2 (no console window) |
| Zip extracts cleanly | `Expand-Archive` to a temp dir | 7 files |
| Every file matches SHA256SUMS.txt | recompute all hashes | all OK |
| The exe actually runs | start it, wait 5 s, check `MainWindowHandle` | window created, then killed |

## Not done (by decision, 2026-12-06)

- **No code signing.** `signtool` is not installed and no certificate exists;
  SmartScreen will warn on first run. RELEASE-NOTES.txt says so.
- **No NSIS installer.** `makensis` is not installed. The wails scaffold has
  `create:nsis:installer` ready for when it is.
- **No MSIX.** Needs `wails3 tool msix-install-tools` plus a certificate.
- **Windows x64 only.** `build/darwin`, `build/linux`, `build/ios`,
  `build/android` targets exist but were not built or verified.
