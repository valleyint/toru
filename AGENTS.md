# AGENTS.md

Guidance for AI coding agents working in `/home/darshan/upac` (**Toru**).

## Project Overview

**Toru** (Go module `toru`, Go 1.25+) is a `pacman`-compatible CLI wrapper that translates Arch Linux package names via Repology and executes operations through `lix` (default) or `yay`, while maintaining cross-machine, architectureless package and `PATH` binary parity.

- **Coding style:** Follow the Google Go Style Guide and Effective Go. Write clean pkgsite/godoc-compatible doc comments and avoid lengthy inline comments.
- **CLI contract:** Preserve 1:1 `pacman` flag semantics (`-S`, `-R`, `-Q`, `-D`, `-U`, `-F`, `-T`, grouped short flags like `-Syu` / `-Rns`, and long flags) with zero subcommands. Bucket targeting uses only `package:bucket` syntax (all preceding targets before `:` map to that bucket; works in `-S`, `-R`, `-D`) plus `-B` (tree display / set active), `-Ba` (add machine), `-Br` (remove machine), and `-Bi <child>::<parent>` (nest bucket). Backend override uses `--backend=lix|yay`. Sync and adoption run automatically on `-Syu`/`-Sy`, configured via `~/.config/toru/config.json`.
- **Default backend:** `lix` (modern Flakes via `nix profile`).

## Repository Layout

- `main.go` — CLI entrypoint wiring argument parsing, `BoltHold` store, `config.json`, Repology translation, bucket operations, backend execution, and automatic update adoption/reconciliation.
- `cmd/torud/main.go` — Standalone passive peer-to-peer HTTP/Unix-socket sync daemon driven by `~/.config/toru/config.json`.
- `pkg/cli/` — `pacman` and `-B` argument/modifier parser (`parser.go`, `parser_test.go`).
- `pkg/backend/` — `Runner` interface, backend registry (`backend.go`), per-machine config (`config.go` for `~/.config/toru/config.json` with `backends`, `buckets`, `listen`, `peers`), and pre-existing package adoption (`adopt.go`), plus implementations:
  - `pkg/backend/lix/` — Lix/Flakes runner (`nix profile install`, `upgrade`, `remove`, `store gc`, and `Inventory()`).
  - `pkg/backend/yay/` — Native Arch/AUR command reconstructor invoking `yay` and `Inventory()` via `pacman -Qi`/`-Ql`.
- `pkg/repology/` — Rate-limited (1 req/sec) Repology client using `/tools/project-by` redirects and URL `path.Base` fallback (`client.go`, `client_test.go`).
- `pkg/cache/` — Local pure-Go `bbolt` + `BoltHold` JSON document store (`models.go`, `store.go`, `store_test.go`).
- `pkg/state/` — P2P JSON-over-HTTP sync engine (`manager.go`), bucket-scoped reconciliation & ghost-dependency cleanup (`reconcile.go`), HTTP/Unix-socket daemon transport (`transport.go`), and multi-peer tests (`manager_test.go`).
- `docs/impliment/` — Implementation plans and task checklists (`implementation_plan.md`, `task.md`).

## Architecture & Design Constraints

Always check [docs/impliment/implementation_plan.md](docs/impliment/implementation_plan.md) and [docs/impliment/task.md](docs/impliment/task.md) before modifying storage or sync behavior:

1. **Documentation location:** Keep all implementation plans and task tracking files in `./docs/impliment/` inside this repository (not outside the workspace).
2. **Storage & Sync direction (in progress):**
   - **Do NOT use JSON event files on disk** (the `~/.config/toru/sync/events/*.json` emitter in `pkg/state/manager.go` is deprecated and scheduled for removal).
   - **Do NOT introduce niche unpackaged C extensions** (e.g., `crsqlite.so`) or external database servers/daemons (e.g., CouchDB, SurrealDB).
   - Target local store: pure-Go **`go.etcd.io/bbolt` + `github.com/timshannon/bolthold`** with JSON document serialization (`json.Marshal`/`json.Unmarshal`) and `boltholdIndex` tags for crash-safe ACID queries.
   - Target sync model: **Peer-to-Peer JSON over HTTP** exchanging `PackageIntent` (with Lamport clocks), `PeerSnapshot`, and `Translation` records directly between machines.
3. **Ghost-dependency prevention:** Keep explicit installs (`IsExplicit`), parity binary installs (`IsParitySync`), and dependency parent links (`Parents` / `is_dependency_of`) distinct. Transitive `PATH` parity installs must never be promoted into replicated explicit intent, and should only be garbage-collected once local parents are gone and no active peer still exposes the binary.
4. **Tooling constraints:** Do not use Python scripts for workspace tasks or automation; stick to Go tooling and standard CLI utilities.

## Build & Test

Run all unit tests (safe to run locally—backends use `ExecFunc` mocks, Repology uses `httptest`, and storage tests use temp directories):

```bash
go test -v ./...
```

Build the binary (note `toru`, `build`, and `bin` are listed in `.gitignore`):

```bash
go build -o toru main.go
```

When adding or editing backend/sync/storage code:
- Mock command execution via `ExecFunc` on runners so tests never invoke `nix`, `yay`, or `pacman` on the host.
- Mock network peers and Repology via `net/http/httptest`.
- Never write test artifacts to the user's real `~/.toru.db` or `~/.config/toru/`.
