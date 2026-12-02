package cache

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/timshannon/bolthold"
	bolt "go.etcd.io/bbolt"
)

// ErrNotFound is returned when a requested record does not exist in the store.
var ErrNotFound = bolthold.ErrNotFound

// Store wraps a BoltHold instance backed by bbolt with JSON document encoding.
type Store struct {
	db *bolthold.Store
}

// NewStore opens or creates the bbolt database at dbPath with JSON encoding
// and a file-lock timeout suitable for overlapping CLI invocations.
func NewStore(dbPath string) (*Store, error) {
	opts := &bolthold.Options{
		Encoder: json.Marshal,
		Decoder: json.Unmarshal,
		Options: &bolt.Options{
			Timeout: 5 * time.Second,
		},
	}

	db, err := bolthold.Open(dbPath, 0600, opts)
	if err != nil {
		return nil, fmt.Errorf("open bolthold store: %w", err)
	}

	return &Store{db: db}, nil
}

// Close closes the underlying bbolt database.
func (s *Store) Close() error {
	return s.db.Close()
}

// --- Local Metadata & Clocks ---

func (s *Store) getMetaTx(tx *bolt.Tx) (LocalMeta, error) {
	var meta LocalMeta
	err := s.db.TxGet(tx, localMetaKey, &meta)
	if errors.Is(err, bolthold.ErrNotFound) {
		return LocalMeta{Key: localMetaKey}, nil
	}
	return meta, err
}

// NextClock atomically increments and returns the local Lamport clock.
func (s *Store) NextClock() (int64, error) {
	var next int64
	err := s.db.Bolt().Update(func(tx *bolt.Tx) error {
		meta, err := s.getMetaTx(tx)
		if err != nil {
			return err
		}
		meta.LamportClock++
		next = meta.LamportClock
		return s.db.TxUpsert(tx, localMetaKey, meta)
	})
	return next, err
}

// ObserveClock advances the local Lamport clock to remain strictly ahead of
// or equal to remoteClock.
func (s *Store) ObserveClock(remoteClock int64) error {
	return s.db.Bolt().Update(func(tx *bolt.Tx) error {
		meta, err := s.getMetaTx(tx)
		if err != nil {
			return err
		}
		if remoteClock > meta.LamportClock {
			meta.LamportClock = remoteClock
			return s.db.TxUpsert(tx, localMetaKey, meta)
		}
		return nil
	})
}

// NextSnapshotSeq atomically increments and returns the local snapshot sequence number.
func (s *Store) NextSnapshotSeq() (int64, error) {
	var next int64
	err := s.db.Bolt().Update(func(tx *bolt.Tx) error {
		meta, err := s.getMetaTx(tx)
		if err != nil {
			return err
		}
		meta.SnapshotSeq++
		next = meta.SnapshotSeq
		return s.db.TxUpsert(tx, localMetaKey, meta)
	})
	return next, err
}

// ActiveBucketID returns the currently active bucket ID, or an empty string if unset.
func (s *Store) ActiveBucketID() (string, error) {
	var meta LocalMeta
	err := s.db.Get(localMetaKey, &meta)
	if errors.Is(err, bolthold.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return meta.ActiveBucketID, nil
}

// SetActiveBucket persists bucketID as the active bucket after verifying it exists.
func (s *Store) SetActiveBucket(bucketID string) error {
	return s.db.Bolt().Update(func(tx *bolt.Tx) error {
		var b Bucket
		if err := s.db.TxGet(tx, bucketID, &b); err != nil {
			return err
		}
		meta, err := s.getMetaTx(tx)
		if err != nil {
			return err
		}
		meta.ActiveBucketID = bucketID
		return s.db.TxUpsert(tx, localMetaKey, meta)
	})
}

// --- Translation Cache ---

// GetTranslation returns the cached translated and master names for archName and
// backend. Empty strings and a nil error indicate a cache miss.
func (s *Store) GetTranslation(archName, backend string) (string, string, error) {
	var t Translation
	err := s.db.Get(translationKey(archName, backend), &t)
	if errors.Is(err, bolthold.ErrNotFound) {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	return t.TranslatedName, t.MasterName, nil
}

// SaveTranslation inserts or updates a Repology translation mapping.
func (s *Store) SaveTranslation(archName, backend, translatedName, masterName string) error {
	key := translationKey(archName, backend)
	return s.db.Upsert(key, Translation{
		Key:            key,
		ArchName:       archName,
		Backend:        backend,
		TranslatedName: translatedName,
		MasterName:     masterName,
		UpdatedAt:      time.Now().Unix(),
	})
}

// ListTranslations returns all cached package translations.
func (s *Store) ListTranslations() ([]Translation, error) {
	var out []Translation
	if err := s.db.Find(&out, nil); err != nil {
		return nil, err
	}
	return out, nil
}

// --- Buckets ---

// EnsureDefaultBucket creates the origin-scoped default bucket for machineID if
// it does not exist, and sets it as the active bucket when none is configured.
func (s *Store) EnsureDefaultBucket(machineID string) (Bucket, error) {
	id := DefaultBucketID(machineID)
	var result Bucket
	err := s.db.Bolt().Update(func(tx *bolt.Tx) error {
		err := s.db.TxGet(tx, id, &result)
		if errors.Is(err, bolthold.ErrNotFound) {
			meta, merr := s.getMetaTx(tx)
			if merr != nil {
				return merr
			}
			meta.LamportClock++
			result = Bucket{
				ID:        id,
				Name:      "default",
				Machines:  []string{machineID},
				Clock:     meta.LamportClock,
				Author:    machineID,
				UpdatedAt: time.Now().Unix(),
			}
			if err := s.db.TxUpsert(tx, id, result); err != nil {
				return err
			}
			if meta.ActiveBucketID == "" {
				meta.ActiveBucketID = id
			}
			return s.db.TxUpsert(tx, localMetaKey, meta)
		}
		if err != nil {
			return err
		}

		meta, merr := s.getMetaTx(tx)
		if merr != nil {
			return merr
		}
		if meta.ActiveBucketID == "" {
			meta.ActiveBucketID = id
			return s.db.TxUpsert(tx, localMetaKey, meta)
		}
		return nil
	})
	return result, err
}

// SaveBucket inserts or updates a bucket record.
func (s *Store) SaveBucket(b Bucket) error {
	if b.UpdatedAt == 0 {
		b.UpdatedAt = time.Now().Unix()
	}
	return s.db.Upsert(b.ID, b)
}

// GetBucket fetches a bucket by its unique ID.
func (s *Store) GetBucket(id string) (Bucket, error) {
	var b Bucket
	err := s.db.Get(id, &b)
	return b, err
}

// FindBucketsByName returns all buckets matching display name.
func (s *Store) FindBucketsByName(name string) ([]Bucket, error) {
	var out []Bucket
	err := s.db.Find(&out, bolthold.Where("Name").Eq(name))
	return out, err
}

// ListBuckets returns all known buckets.
func (s *Store) ListBuckets() ([]Bucket, error) {
	var out []Bucket
	if err := s.db.Find(&out, nil); err != nil {
		return nil, err
	}
	return out, nil
}

// EffectiveMachines returns the deduplicated set of machines that receive
// bucketID, combining the bucket's own Machines with any ancestor buckets that
// include it. Cycles in Includes graphs are handled safely.
func (s *Store) EffectiveMachines(bucketID string) ([]string, error) {
	buckets, err := s.ListBuckets()
	if err != nil {
		return nil, err
	}

	byID := make(map[string]Bucket, len(buckets))
	parents := make(map[string][]string)
	for _, b := range buckets {
		byID[b.ID] = b
		for _, childID := range b.Includes {
			parents[childID] = append(parents[childID], b.ID)
		}
	}

	if _, ok := byID[bucketID]; !ok {
		return nil, ErrNotFound
	}

	visited := make(map[string]bool)
	machineSet := make(map[string]struct{})
	queue := []string{bucketID}

	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		if visited[curr] {
			continue
		}
		visited[curr] = true

		b, ok := byID[curr]
		if !ok {
			continue
		}
		for _, m := range b.Machines {
			if m == GlobalMachineWildcard {
				return []string{GlobalMachineWildcard}, nil
			}
			machineSet[m] = struct{}{}
		}
		for _, p := range parents[curr] {
			if !visited[p] {
				queue = append(queue, p)
			}
		}
	}

	out := make([]string, 0, len(machineSet))
	for m := range machineSet {
		out = append(out, m)
	}
	slices.Sort(out)
	return out, nil
}

// --- Package Intents ---

// SetPackageIntent inserts or updates a replicated package intent record.
func (s *Store) SetPackageIntent(intent PackageIntent) error {
	if intent.UpdatedAt == 0 {
		intent.UpdatedAt = time.Now().Unix()
	}
	return s.db.Upsert(intent.ArchName, intent)
}

// GetPackageIntent retrieves the replicated intent for archName.
func (s *Store) GetPackageIntent(archName string) (PackageIntent, error) {
	var intent PackageIntent
	err := s.db.Get(archName, &intent)
	return intent, err
}

// ListPackageIntents returns all replicated package intents.
func (s *Store) ListPackageIntents() ([]PackageIntent, error) {
	var out []PackageIntent
	if err := s.db.Find(&out, nil); err != nil {
		return nil, err
	}
	return out, nil
}

// ListPackageIntentsByBucket returns all package intents assigned to bucketID.
func (s *Store) ListPackageIntentsByBucket(bucketID string) ([]PackageIntent, error) {
	var out []PackageIntent
	err := s.db.Find(&out, bolthold.Where("BucketID").Eq(bucketID))
	return out, err
}

// MovePackageBucket reassigns archName to targetBucketID and advances its Lamport clock.
func (s *Store) MovePackageBucket(archName, targetBucketID, author string) (PackageIntent, error) {
	var intent PackageIntent
	err := s.db.Bolt().Update(func(tx *bolt.Tx) error {
		var b Bucket
		if err := s.db.TxGet(tx, targetBucketID, &b); err != nil {
			return fmt.Errorf("target bucket %q: %w", targetBucketID, err)
		}
		if err := s.db.TxGet(tx, archName, &intent); err != nil {
			return err
		}
		meta, err := s.getMetaTx(tx)
		if err != nil {
			return err
		}
		meta.LamportClock++
		intent.BucketID = targetBucketID
		intent.Clock = meta.LamportClock
		intent.Author = author
		intent.UpdatedAt = time.Now().Unix()

		if err := s.db.TxUpsert(tx, localMetaKey, meta); err != nil {
			return err
		}
		return s.db.TxUpsert(tx, archName, intent)
	})
	return intent, err
}

// --- Local Packages & Dependencies ---

// MarkInstalled records or updates a local package installation while
// preserving any existing dependency parent links.
func (s *Store) MarkInstalled(archName, backend string, isExplicit, isParitySync bool) error {
	key := localPackageKey(archName, backend)
	return s.db.Bolt().Update(func(tx *bolt.Tx) error {
		var pkg LocalPackage
		err := s.db.TxGet(tx, key, &pkg)
		if errors.Is(err, bolthold.ErrNotFound) {
			pkg = LocalPackage{
				Key:         key,
				ArchName:    archName,
				Backend:     backend,
				InstalledAt: time.Now().Unix(),
			}
		} else if err != nil {
			return err
		}
		pkg.IsExplicit = isExplicit
		pkg.IsParitySync = isParitySync
		return s.db.TxUpsert(tx, key, pkg)
	})
}

// GetLocalPackage retrieves a locally installed package record for archName and backend.
func (s *Store) GetLocalPackage(archName, backend string) (LocalPackage, error) {
	var pkg LocalPackage
	err := s.db.Get(localPackageKey(archName, backend), &pkg)
	return pkg, err
}

// RemovePackage deletes a local package, cascades removal of parent dependency
// references on the same backend, and removes its tracked PATH binaries.
func (s *Store) RemovePackage(archName, backend string) error {
	key := localPackageKey(archName, backend)
	return s.db.Bolt().Update(func(tx *bolt.Tx) error {
		if err := s.db.TxDelete(tx, key, LocalPackage{}); err != nil && !errors.Is(err, bolthold.ErrNotFound) {
			return err
		}

		var backendPkgs []LocalPackage
		if err := s.db.TxFind(tx, &backendPkgs, bolthold.Where("Backend").Eq(backend)); err != nil {
			return err
		}
		for _, p := range backendPkgs {
			idx := slices.Index(p.Parents, archName)
			if idx == -1 {
				continue
			}
			p.Parents = slices.Delete(p.Parents, idx, idx+1)
			if err := s.db.TxUpsert(tx, p.Key, p); err != nil {
				return err
			}
		}

		return s.db.TxDeleteMatching(tx, &PathBinary{},
			bolthold.Where("ArchName").Eq(archName).And("Backend").Eq(backend))
	})
}

// AddDependency records parentArch as a dependency parent of childArch on backend.
func (s *Store) AddDependency(parentArch, childArch, backend string) error {
	childKey := localPackageKey(childArch, backend)
	return s.db.Bolt().Update(func(tx *bolt.Tx) error {
		var child LocalPackage
		if err := s.db.TxGet(tx, childKey, &child); err != nil {
			return err
		}
		if slices.Contains(child.Parents, parentArch) {
			return nil
		}
		child.Parents = append(child.Parents, parentArch)
		slices.Sort(child.Parents)
		return s.db.TxUpsert(tx, childKey, child)
	})
}

// IsOrphan reports whether archName on backend has no remaining parents and is
// neither explicitly installed nor held for parity sync.
func (s *Store) IsOrphan(archName, backend string) (bool, error) {
	var pkg LocalPackage
	err := s.db.Get(localPackageKey(archName, backend), &pkg)
	if errors.Is(err, bolthold.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return len(pkg.Parents) == 0 && !pkg.IsExplicit && !pkg.IsParitySync, nil
}

// HasPackageAnyBackend reports whether archName is installed under any local backend.
func (s *Store) HasPackageAnyBackend(archName string) (bool, error) {
	count, err := s.db.Count(&LocalPackage{}, bolthold.Where("ArchName").Eq(archName))
	return count > 0, err
}

// ListLocalPackages returns all locally tracked packages across all backends.
func (s *Store) ListLocalPackages() ([]LocalPackage, error) {
	var out []LocalPackage
	if err := s.db.Find(&out, nil); err != nil {
		return nil, err
	}
	return out, nil
}

// ListParityPackages returns all local packages installed for cross-machine PATH parity.
func (s *Store) ListParityPackages() ([]LocalPackage, error) {
	var out []LocalPackage
	err := s.db.Find(&out, bolthold.Where("IsParitySync").Eq(true))
	return out, err
}

// --- PATH Binaries ---

// AddBinary records a PATH executable provided by archName on backend.
func (s *Store) AddBinary(binaryName, archName, backend string) error {
	key := pathBinaryKey(binaryName, archName, backend)
	return s.db.Upsert(key, PathBinary{
		Key:        key,
		BinaryName: binaryName,
		ArchName:   archName,
		Backend:    backend,
	})
}

// RemoveBinariesForPackage deletes all tracked PATH binaries for archName on backend.
func (s *Store) RemoveBinariesForPackage(archName, backend string) error {
	return s.db.DeleteMatching(&PathBinary{},
		bolthold.Where("ArchName").Eq(archName).And("Backend").Eq(backend))
}

// HasBinaryAnyBackend reports whether binaryName is provided by any local backend.
func (s *Store) HasBinaryAnyBackend(binaryName string) (bool, error) {
	count, err := s.db.Count(&PathBinary{}, bolthold.Where("BinaryName").Eq(binaryName))
	return count > 0, err
}

// ListBinaries returns all tracked local PATH binaries.
func (s *Store) ListBinaries() ([]PathBinary, error) {
	var out []PathBinary
	if err := s.db.Find(&out, nil); err != nil {
		return nil, err
	}
	return out, nil
}

// --- Peer Snapshots ---

// SavePeerSnapshot inserts or updates the latest snapshot for a peer machine.
func (s *Store) SavePeerSnapshot(snap PeerSnapshot) error {
	if snap.UpdatedAt == 0 {
		snap.UpdatedAt = time.Now().Unix()
	}
	return s.db.Upsert(snap.MachineID, snap)
}

// GetPeerSnapshot retrieves the stored snapshot for machineID.
func (s *Store) GetPeerSnapshot(machineID string) (PeerSnapshot, error) {
	var snap PeerSnapshot
	err := s.db.Get(machineID, &snap)
	return snap, err
}

// ListPeerSnapshots returns all stored peer snapshots.
func (s *Store) ListPeerSnapshots() ([]PeerSnapshot, error) {
	var out []PeerSnapshot
	if err := s.db.Find(&out, nil); err != nil {
		return nil, err
	}
	return out, nil
}
