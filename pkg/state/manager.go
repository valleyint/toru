// Package state implements Toru's peer-to-peer synchronization, deterministic
// CRDT-style state merging, bucket-scoped reconciliation, and PATH binary diffing.
package state

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"toru/pkg/cache"
)

// SyncBundle is the JSON payload exchanged over HTTP between Toru peers.
type SyncBundle struct {
	SenderID     string                `json:"sender_id"`
	Buckets      []cache.Bucket        `json:"buckets"`
	Intents      []cache.PackageIntent `json:"intents"`
	Snapshots    []cache.PeerSnapshot  `json:"snapshots"`
	Translations []cache.Translation   `json:"translations"`
}

// Manager coordinates local state snapshots, peer synchronization, and
// reconciliation planning for a single machine.
type Manager struct {
	Store          *cache.Store
	MachineID      string
	ActiveBackends []string
	HTTPClient     *http.Client
}

// NewManager creates a Manager backed by store for machineID and activeBackends.
func NewManager(store *cache.Store, machineID string, activeBackends []string) *Manager {
	return &Manager{
		Store:          store,
		MachineID:      machineID,
		ActiveBackends: activeBackends,
		HTTPClient:     &http.Client{Timeout: 10 * time.Second},
	}
}

// BuildSnapshot captures the current local packages and PATH binaries into a
// PeerSnapshot with an incremented sequence number and saves it to the store.
func (m *Manager) BuildSnapshot() (cache.PeerSnapshot, error) {
	localPkgs, err := m.Store.ListLocalPackages()
	if err != nil {
		return cache.PeerSnapshot{}, fmt.Errorf("list local packages: %w", err)
	}
	bins, err := m.Store.ListBinaries()
	if err != nil {
		return cache.PeerSnapshot{}, fmt.Errorf("list binaries: %w", err)
	}
	seq, err := m.Store.NextSnapshotSeq()
	if err != nil {
		return cache.PeerSnapshot{}, fmt.Errorf("next snapshot seq: %w", err)
	}

	installed := make([]cache.InstalledRef, 0, len(localPkgs))
	for _, p := range localPkgs {
		installed = append(installed, cache.InstalledRef{
			ArchName:     p.ArchName,
			Backend:      p.Backend,
			IsExplicit:   p.IsExplicit,
			IsParitySync: p.IsParitySync,
		})
	}

	pathBins := make([]cache.BinaryRef, 0, len(bins))
	for _, b := range bins {
		pathBins = append(pathBins, cache.BinaryRef{
			BinaryName: b.BinaryName,
			ArchName:   b.ArchName,
			Backend:    b.Backend,
		})
	}

	snap := cache.PeerSnapshot{
		MachineID:      m.MachineID,
		ActiveBackends: m.ActiveBackends,
		SnapshotSeq:    seq,
		Installed:      installed,
		PathBinaries:   pathBins,
		UpdatedAt:      time.Now().Unix(),
	}
	if err := m.Store.SavePeerSnapshot(snap); err != nil {
		return cache.PeerSnapshot{}, fmt.Errorf("save local snapshot: %w", err)
	}
	return snap, nil
}

// ExportBundle reads all replicated state from the local store into a SyncBundle.
func (m *Manager) ExportBundle() (SyncBundle, error) {
	buckets, err := m.Store.ListBuckets()
	if err != nil {
		return SyncBundle{}, fmt.Errorf("list buckets: %w", err)
	}
	intents, err := m.Store.ListPackageIntents()
	if err != nil {
		return SyncBundle{}, fmt.Errorf("list intents: %w", err)
	}
	snapshots, err := m.Store.ListPeerSnapshots()
	if err != nil {
		return SyncBundle{}, fmt.Errorf("list snapshots: %w", err)
	}
	translations, err := m.Store.ListTranslations()
	if err != nil {
		return SyncBundle{}, fmt.Errorf("list translations: %w", err)
	}

	return SyncBundle{
		SenderID:     m.MachineID,
		Buckets:      buckets,
		Intents:      intents,
		Snapshots:    snapshots,
		Translations: translations,
	}, nil
}

// MergeBundle deterministically merges a peer's SyncBundle into the local store
// using Lamport clocks for buckets and intents, UpdatedAt for translations, and
// SnapshotSeq for peer snapshots.
func (m *Manager) MergeBundle(bundle SyncBundle) error {
	for _, t := range bundle.Translations {
		localTrans, _, err := m.Store.GetTranslation(t.ArchName, t.Backend)
		if err != nil {
			return err
		}
		if localTrans == "" {
			if err := m.Store.SaveTranslation(t.ArchName, t.Backend, t.TranslatedName, t.MasterName); err != nil {
				return err
			}
			continue
		}
		all, err := m.Store.ListTranslations()
		if err != nil {
			return err
		}
		for _, cur := range all {
			if cur.ArchName == t.ArchName && cur.Backend == t.Backend && t.UpdatedAt > cur.UpdatedAt {
				if err := m.Store.SaveTranslation(t.ArchName, t.Backend, t.TranslatedName, t.MasterName); err != nil {
					return err
				}
				break
			}
		}
	}

	for _, remote := range bundle.Buckets {
		if err := m.Store.ObserveClock(remote.Clock); err != nil {
			return err
		}
		local, err := m.Store.GetBucket(remote.ID)
		if errors.Is(err, cache.ErrNotFound) {
			if err := m.Store.SaveBucket(remote); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if remoteWins(remote.Clock, remote.UpdatedAt, remote.Author, local.Clock, local.UpdatedAt, local.Author) {
			if err := m.Store.SaveBucket(remote); err != nil {
				return err
			}
		}
	}

	for _, remote := range bundle.Intents {
		if err := m.Store.ObserveClock(remote.Clock); err != nil {
			return err
		}
		local, err := m.Store.GetPackageIntent(remote.ArchName)
		if errors.Is(err, cache.ErrNotFound) {
			if err := m.Store.SetPackageIntent(remote); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if remoteWins(remote.Clock, remote.UpdatedAt, remote.Author, local.Clock, local.UpdatedAt, local.Author) {
			if err := m.Store.SetPackageIntent(remote); err != nil {
				return err
			}
		}
	}

	for _, remote := range bundle.Snapshots {
		if remote.MachineID == "" || remote.MachineID == m.MachineID {
			continue
		}
		local, err := m.Store.GetPeerSnapshot(remote.MachineID)
		if errors.Is(err, cache.ErrNotFound) {
			if err := m.Store.SavePeerSnapshot(remote); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if remote.SnapshotSeq > local.SnapshotSeq {
			if err := m.Store.SavePeerSnapshot(remote); err != nil {
				return err
			}
		}
	}

	return nil
}

func remoteWins(rClock, rUpdated int64, rAuthor string, lClock, lUpdated int64, lAuthor string) bool {
	if rClock != lClock {
		return rClock > lClock
	}
	if rUpdated != lUpdated {
		return rUpdated > lUpdated
	}
	return rAuthor > lAuthor
}

// GetEnvironmentBinaries returns all executable names currently present in the
// primary bin directory for backend ("yay" or "lix").
func GetEnvironmentBinaries(backend string) ([]string, error) {
	var binPath string
	switch backend {
	case "yay", "pacman":
		binPath = "/usr/bin"
	case "lix":
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		binPath = filepath.Join(home, ".nix-profile", "bin")
	default:
		return nil, fmt.Errorf("unknown backend: %s", backend)
	}

	entries, err := os.ReadDir(binPath)
	if err != nil {
		if os.IsNotExist(err) {
			return []string{}, nil
		}
		return nil, fmt.Errorf("read bin dir %s: %w", binPath, err)
	}

	binaries := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			binaries = append(binaries, e.Name())
		}
	}
	return binaries, nil
}

// CalculateBinaryDiff returns binary names present in after that were not in before.
func CalculateBinaryDiff(before, after []string) []string {
	beforeSet := make(map[string]struct{}, len(before))
	for _, b := range before {
		beforeSet[b] = struct{}{}
	}

	var added []string
	for _, a := range after {
		if _, exists := beforeSet[a]; !exists {
			added = append(added, a)
		}
	}
	return added
}
