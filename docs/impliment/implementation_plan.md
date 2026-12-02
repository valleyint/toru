# Toru Implementation Plan

This plan details the construction of **Toru**, a native Go CLI that acts as a 1:1 wrapper for `pacman`. It translates Arch Linux package names to their respective backend equivalents using Repology, executes them via `lix`, `nix`, or `yay`, and synchronizes package & `PATH` binary parity across machines peer-to-peer.

## Core Architecture: Pure-Go NoSQL (`bbolt` + `BoltHold`) & P2P JSON Sync

To guarantee out-of-the-box ACID crash safety, queryability with secondary indexes, zero external database daemons, and easy packaging for Arch (AUR) and Nix without niche C extensions, Toru uses:
1. **On Disk (`~/.toru.db`):** **`go.etcd.io/bbolt` + `github.com/timshannon/bolthold`** configured with **JSON document encoding** (`json.Marshal` / `json.Unmarshal`) instead of `gob`, preserving schema compatibility across Toru upgrades while keeping `bbolt`'s `fsync` B+tree crash safety.
2. **Over the Wire (P2P Sync):** **JSON over HTTP** `SyncBundle` exchanges directly between peers (no JSON event files written to disk).

---

## Proposed Changes

### 1. Local Crash-Safe Document Store (`pkg/cache/store.go`)
Migrate from `mattn/go-sqlite3` to `go.etcd.io/bbolt` + `github.com/timshannon/bolthold` (`Encoder: json.Marshal`, `Decoder: json.Unmarshal`):

- **`Translation`**
  - Key: `"<arch_name>:<backend>"`
  - Fields: `ArchName` (`boltholdIndex`), `Backend`, `TranslatedName`, `MasterName`, `UpdatedAt`
- **`Bucket`** *(local vs shared vs global is implicit from machine membership)*
  - Key: `ID` (implicit default local buckets are origin-scoped like `"<machine_id>:default"` to avoid cross-machine collisions)
  - Fields: `ID`, `Name` (`boltholdIndex`), `Machines` (`[]string`, e.g. `["arch-desktop"]` = implicitly local, 2+ = shared, `["*"]` = global), `Includes` (`[]string` of nested child bucket IDs), `SyncBinaries` (`bool`), `Clock` (`int64`), `UpdatedAt`
  - **Nesting rule:** Effective machines of a bucket = its own `Machines` ∪ any parent bucket's `Machines`, allowing a local bucket on one machine to be included inside another machine's bucket.
- **`PackageIntent`** *(replicated across peers via Lamport clock; architectureless)*
  - Key: `ArchName` (each package belongs to **one** bucket at the top level)
  - Fields: `ArchName`, `BucketID` (`boltholdIndex`), `State` (`"installed"` | `"removed"`, `boltholdIndex`), `Clock` (`int64` Lamport clock), `Author` (`machine_id`), `UpdatedAt`
- **`LocalPackage`** *(local machine's actual package & dependency state)*
  - Key: `"<arch_name>:<backend>"`
  - Fields: `ArchName` (`boltholdIndex`), `Backend` (`boltholdIndex`), `IsExplicit` (`boltholdIndex`), `IsParitySync` (`boltholdIndex`), `Parents` (`[]string` tracking `is_dependency_of`), `InstalledAt`
- **`LocalMeta`**
  - Stores local machine state such as `ActiveBucketID` (selected via `-B`).
- **`PathBinary`** *(executables in `/usr/bin` or `~/.nix-profile/bin`)*
  - Key: `"<binary_name>:<arch_name>:<backend>"`
  - Fields: `BinaryName` (`boltholdIndex`), `ArchName` (`boltholdIndex`), `Backend`
- **`PeerSnapshot`** *(latest observed snapshot per peer, including self)*
  - Key: `MachineID`
  - Fields: `MachineID`, `ActiveBackends` (`[]string`), `SnapshotSeq` (`int64`), `Installed` (`[]InstalledRef`), `PathBinaries` (`[]BinaryRef`), `UpdatedAt`

### 2. Per-Machine Config (`~/.config/toru/config.json`) & Automatic Package Adoption
- **Machine Config (`~/.config/toru/config.json`):**
  - Local (non-synced) JSON config holding `backends` (priority order, e.g. `["yay", "lix"]`), `buckets` (subscribed bucket IDs, editable directly in JSON or via `-Ba`/`-Br`), `listen` (default `":7474"`), and `peers` (peer HTTP URLs).
  - Reconciles `buckets` with `BoltHold` so adding/removing entries subscribes/unsubscribes the host.
  - Synced installs walk `backends` in priority order and pick the first compatible backend (unless overridden by `--backend=`).
  - Cross-backend deduplication checks `LocalPackage` and `PathBinary` across all listed backends so shared dependencies/binaries (e.g. `gcc` already provided by `yay`) are not redundantly installed on `lix`.
- **Automatic Package Adoption (on `-Syu` / `-Sy`):**
  - Scans all backends in `config.json` (`pacman -Qi`/`-Ql` for `yay`, `nix profile list --json` for `lix`) and records existing packages, dependencies, and `PathBinary` ownership into the machine's implicit local default bucket (`<hostname>:default`, never the active bucket).

### 3. CLI Frontend & Bucket UX (`pkg/cli/parser.go`, `main.go`)
Preserve 1:1 `pacman` flags (`-S`, `-R`, `-Q`, `-D`, `-U`, `-F`, `-T`) with zero subcommands:

- **`package:bucket` Target Grouping (only bucket target format; no `--bucket=` flag):**
  - Every package target preceding a `:<bucket>` token is assigned to that bucket.
  - Examples:
    - `toru -S git htop neovim:dev` → assigns `git`, `htop`, and `neovim` to bucket `dev`.
    - `toru -S git htop:dev ripgrep:cli curl` → `git` + `htop` go to `dev`, `ripgrep` goes to `cli`, and `curl` goes to the currently active bucket.
    - Also supports standalone `:bucket` tokens (`toru -S git htop :dev`) and `toru -D git neovim:dev` (moving existing packages into `dev`).
  - Referencing a non-existent bucket prompts `Y/n` to create it implicitly.
- **`-B` Bucket Operations:**
  - `toru -B`: prints the full bucket hierarchy (nested `Includes`, machine membership, and packages) with the currently active bucket highlighted.
  - `toru -B <bucket>`: sets `<bucket>` as active (prompts `Y/n` to create if missing).
  - `toru -Ba <bucket> [<machine|*>]`: adds machine to bucket (defaults to current host and updates `config.json`).
  - `toru -Br <bucket> [<machine>]`: removes machine from bucket (defaults to current host and updates `config.json`).
  - `toru -Bi <child>::<parent>`: nests `<child>` inside `<parent>`.

### 4. Peer-to-Peer Sync & Passive Daemon (`pkg/state/`, `cmd/torud/main.go`)
- **Sync Payloads (`SyncBundle` over HTTP JSON):**
  - Exchanges `[]Bucket`, `[]PackageIntent`, `[]PeerSnapshot`, and `[]Translation`.
- **Deterministic CRDT-Style Merge (`MergeBundle`):**
  - `Translation`: newest `UpdatedAt` wins so Repology results propagate automatically to all peers.
  - `Bucket` & `PackageIntent`: highest Lamport `Clock` wins; concurrent same-clock conflicts break deterministically via `(UpdatedAt, Author)`.
  - `PeerSnapshot`: highest `SnapshotSeq` per `MachineID` wins.
- **Reconciliation & Ghost-Package Prevention (`ComputePlan`):**
  - Triggered automatically on `-Syu` / `-Sy` against `cfg.Peers`.
  - **Bucket-Scoped Parity:** Only `PackageIntent` records whose bucket's effective machines include this machine are kept installed; packages moved out of scope or marked `"removed"` are uninstalled.
  - **PATH Binary Parity:** Compares `PathBinaries` from peers sharing a `SyncBinaries == true` bucket; missing binaries install with `IsParitySync = true` and are never promoted into `PackageIntent`.
  - **Orphan / Ghost Cleanup:** Uninstalls `LocalPackage` where `IsParitySync && !IsExplicit && len(Parents) == 0` once no peer still exposes that binary/package.
- **Passive Peer Daemon (`cmd/torud/main.go`):**
  - Standalone daemon binary (`torud`) driven by `~/.config/toru/config.json` (`listen` + `~/.config/toru/toru.sock`) that serves `/v1/sync` and `/v1/state` continuously without mutating packages on its own.

### 5. Already Completed Components
- `pkg/cli/parser.go`: Full pacman flag & modifier parser (default backend: `lix`).
- `pkg/backend/lix/lix.go`: Flake-based Lix runner (`nix profile`) + `Inventory()`.
- `pkg/backend/yay/yay.go`: Native `yay`/`pacman` passthrough runner + `Inventory()`.
- `pkg/backend/config.go` & `adopt.go`: Per-machine `config.json` (`backends` + `buckets`), `ResolveBackend`, and `AdoptAll`.
- `pkg/cache/`: Pure-Go `bbolt` + `BoltHold` store with JSON encoding.
- `pkg/repology/client.go`: Rate-limited Repology API translator with redirect fallback.

---

## Verification Plan
- **CLI Parser Tests (`pkg/cli/parser_test.go`):** Verify `package:bucket` multi-target grouping, `-B` (display vs set active bucket), bucket subcommands, and existing 1:1 `pacman` flags.
- **Store Tests (`pkg/cache/store_test.go`):** Verify `BoltHold` JSON serialization, secondary-index queries, bucket nesting & effective membership, `ActiveBucketID`, and `Parents` dependency cleanup.
- **P2P Sync Tests (`pkg/state/manager_test.go`):**
  - Spin up multiple in-process `httptest` peers (e.g., dual-backend Arch `yay`+`lix` + Nix `lix` + `aarch64` peer).
  - Verify implicit local buckets stay isolated until shared/included in another bucket, and moving a package between buckets converges cleanly.
  - Verify Lamport clock convergence and the ghost-dependency scenario (`a -> b` removal without reinstall loop).
- **Regression:** Run `go test -v ./...` and `go build -o toru main.go`.
