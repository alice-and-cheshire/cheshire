# AGENTS.md — Cheshire project conventions

For everyone who writes code in this repository (people and agents). Architecture and phases
are in [docs/design.md](docs/design.md) and [docs/plan.md](docs/plan.md); this file holds the
rules that do not follow from the code but were decided.

## Layout

- **Standard Go project layout**: `cmd/<service>/` holds the entry points (one `main.go` per
  service), `internal/` all the other code in packages by domain (`internal/audio`,
  `internal/station`, `internal/hub`, …), `gen/` only generated protobuf code, `proto/` the
  generation source, `toolchain/` and `firmware/` the build. The directory tree in design.md §8
  is canonical; a new place has to fit that tree, not be invented.
- Nothing outside the module imports `internal/`; the compiler enforces that. Inside, domains
  do not form import cycles either.
- Yandex's proprietary binaries and models never go into git or into build artifacts; at run
  time they are only `dlopen`ed (see `internal/audio/yevil`). Everyone takes them from their own
  speaker ([docs/device-access.md](docs/device-access.md)).
- The repository is public. No personal data: addresses, domains, serial numbers, people's
  names, keys or links to anyone's infrastructure. Code, tests, fixtures and docs use only made-up
  values (`hub.example.lan`, `192.0.2.x`, `STATION-1`). Service addresses are settings without
  defaults.
- How to get root on a speaker and how to flash it stays outside the repository: only links to
  third-party projects in `docs/device-access.md`. No access recipes and no addresses from the
  disassembler go here.

## Principles

- **SOLID.** The key points of flexibility are interfaces implemented by both the stock hardware
  and test fakes: `Framebuffer` (LED), `Scene`, the IPC transport, codecs. Substitutability is
  checked by tests with fakes; tests must not need the hardware.
- **One package, one responsibility.** If a package gains two unrelated reasons to change, it is
  two packages.

## Files

- **A file that grows too big is a symptom**: there is a shared abstraction in it. Split along
  that abstraction (see `internal/station/leds`: `leds.go`/`scene.go`/`renderer.go`/
  `brightness.go`), not just in half by line count. The shared abstraction moves into its own
  file or package and gets reused.
- Rule of thumb: once a file passes ~300–400 lines or describes more than one thing, stop and
  think about splitting it.

## What the code looks like

- Doc comments are in English and explain "why", not retell the signature. Style reference:
  `internal/audio/yevil`.
- cgo only behind build tags: `cgo && linux && arm` for the speaker hardware
  (`internal/audio/yevil`, `cmd/yevil-check`), a stub returning `ErrUnavailable` for other
  platforms, so `go vet ./...` and `go test ./...` pass on a dev machine (darwin/arm64) without
  the hardware and the blobs.
- Signatures of external C APIs recovered by reverse engineering are pinned by tests (example:
  the live layout of the event enum in `internal/audio/yevil`).
- New dependencies only deliberately: `go get`, then `go mod tidy`, and only when the standard
  library really is not enough.
- Tests are mandatory for logic; hardware-dependent ones sit behind an env variable
  (`CHESHIRE_*_LIVE=1`) or skip.
