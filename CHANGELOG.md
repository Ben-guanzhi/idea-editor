# Changelog

All notable changes to this project are documented here.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.1.0] - 2026-12-06

First tagged release. The product is an MVP: the capability matrix and the
gaps against the reference projects are tracked in `PLAN.md`.

### Added

- Boundary gate as an executable test (`boundary_test.go`). One command —
  `go test -run TestBoundary .` — fails the build when the dependency
  direction is broken: `domain` may not import `app`, `adapters`, the UI
  toolkit or the OS/network packages; `app` may not import `adapters`; an
  adapter may not import another adapter; the module may not import another
  product's source; and `go.mod` may not carry a local `replace`. The gate is
  part of every `go test ./...` run and is wired into `wails3 task check`.
- `toolchain go1.27.4` in `go.mod`, so a `GOWORK=off` build does not fall back
  to an older base toolchain carrying already-fixed standard-library
  advisories (`govulncheck` reported 11 on the fallback, none on 1.27.4).
- `internal/domain/save` + `internal/app/saveflow`: the guarded save chain
  (conflict decision, history quota, snapshot id rules) as pure rules and
  orchestration, with `internal/adapters/localfs` doing the IO.
- `internal/domain/lspframe`: the LSP `Content-Length` framing, extracted as
  pure transport (the piece `DECISIONS-P6-2026-12-05 §P6-D07` named as
  independently liftable).
- `internal/domain/gitstatus`: `git status --porcelain=v1 -z` parsing and the
  conflict matrix, as pure text-to-structure mapping.
- `internal/domain/fileindex` + `internal/domain/watch` +
  `internal/app/projectindex` + `internal/adapters/localfs`: the Quick Open
  file index and the project watcher behind ports, with the filesystem and
  fsnotify adapters wired by `main.go`.
- README sections for building, testing, the boundary gate and the two
  prerequisites (build the frontend before `go build`; pin the toolchain for
  vulnerability scans).
- `docs/BASELINE-2026-12-05.md` (audit and build baseline) and
  `docs/EVOLUTION.md` (slice plan and per-slice records).

### Changed

- `main.go` is now the only place that knows concrete adapter types: it
  assembles `projectindex` and `saveflow` and passes them to `IDEService`.
- `fileindex.go`, `watcher.go`, `saveguard.go`, `localhistory.go`,
  `gitstatus.go` and the LSP framing in `lspclient.go` became thin transport
  bindings; their behaviour is pinned by characterization tests written
  against the previous code.

### Fixed

- `gofmt` debt: the four source files and three `build/ios` scaffolding files
  that were not gofmt-clean are now formatted (whitespace/alignment only).

### Notes

- `go build ./...` still fails on the `build/ios` package on non-iOS hosts:
  `build/ios/app_options_default.go` carries `//go:build !ios`, so on Windows
  the package compiles without a `main()` while `main_ios.go` is `//go:build
  ios`. This predates the work above, is a wails scaffold trait, and does not
  affect `wails3 build`. `go build .` is the supported whole-product check.
- `go test -race ./...` passes with no data races (gcc 13.2.0, CGO_ENABLED=1).
  It had been recorded as unverified because the host was assumed to lack cgo.
- No CI pipeline exists yet; a draft is in
  `docs/current/PROPOSALS-2026-12-05/DRAFT-CI-MINIMAL-idea-editor.md`.
