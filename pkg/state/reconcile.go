package state

import (
	"fmt"
	"slices"

	"toru/pkg/cache"
)

// ReconciliationPlan lists the package operations required to converge the
// local machine with replicated bucket intents and peer PATH binary parity.
type ReconciliationPlan struct {
	InstallExplicit []string `json:"install_explicit"`
	InstallParity   []string `json:"install_parity"`
	Remove          []string `json:"remove"`
}

// ComputePlan evaluates replicated buckets, package intents, local packages,
// and peer snapshots to determine what must be installed or removed locally.
func (m *Manager) ComputePlan() (ReconciliationPlan, error) {
	buckets, err := m.Store.ListBuckets()
	if err != nil {
		return ReconciliationPlan{}, fmt.Errorf("list buckets: %w", err)
	}
	intents, err := m.Store.ListPackageIntents()
	if err != nil {
		return ReconciliationPlan{}, fmt.Errorf("list intents: %w", err)
	}
	localPkgs, err := m.Store.ListLocalPackages()
	if err != nil {
		return ReconciliationPlan{}, fmt.Errorf("list local packages: %w", err)
	}
	snapshots, err := m.Store.ListPeerSnapshots()
	if err != nil {
		return ReconciliationPlan{}, fmt.Errorf("list peer snapshots: %w", err)
	}

	activeBuckets := make(map[string]bool)
	activeSyncBinBuckets := make(map[string][]string)

	for _, b := range buckets {
		machines, err := m.Store.EffectiveMachines(b.ID)
		if err != nil {
			return ReconciliationPlan{}, fmt.Errorf("effective machines for %s: %w", b.ID, err)
		}
		if bucketTargetsMachine(machines, m.MachineID) {
			activeBuckets[b.ID] = true
			if b.SyncBinaries {
				activeSyncBinBuckets[b.ID] = machines
			}
		}
	}

	intentByPkg := make(map[string]cache.PackageIntent, len(intents))
	for _, intent := range intents {
		intentByPkg[intent.ArchName] = intent
	}

	localExplicit := make(map[string]bool)
	for _, lp := range localPkgs {
		if lp.IsExplicit {
			localExplicit[lp.ArchName] = true
		}
	}

	installExplicitSet := make(map[string]bool)
	removeSet := make(map[string]bool)

	for _, intent := range intents {
		inScope := activeBuckets[intent.BucketID]
		if intent.State == cache.IntentStateInstalled && inScope {
			hasPkg, err := m.Store.HasPackageAnyBackend(intent.ArchName)
			if err != nil {
				return ReconciliationPlan{}, err
			}
			if !hasPkg {
				installExplicitSet[intent.ArchName] = true
			}
			continue
		}
		if localExplicit[intent.ArchName] {
			removeSet[intent.ArchName] = true
		}
	}

	// Collect parity binary candidates from peers that share an active SyncBinaries bucket.
	neededParityPkgs := make(map[string]bool)
	installParitySet := make(map[string]bool)

	for _, snap := range snapshots {
		if snap.MachineID == m.MachineID {
			continue
		}
		if !peerSharesSyncBinBucket(snap.MachineID, activeSyncBinBuckets) {
			continue
		}

		peerParityOnly := make(map[string]bool)
		for _, ref := range snap.Installed {
			if ref.IsParitySync && !ref.IsExplicit {
				peerParityOnly[ref.ArchName] = true
			}
		}

		for _, bin := range snap.PathBinaries {
			if bin.ArchName == "" || peerParityOnly[bin.ArchName] {
				continue
			}

			if intent, hasIntent := intentByPkg[bin.ArchName]; hasIntent {
				if intent.State != cache.IntentStateInstalled {
					continue
				}
				if _, ok := activeSyncBinBuckets[intent.BucketID]; !ok {
					continue
				}
			}

			neededParityPkgs[bin.ArchName] = true

			if installExplicitSet[bin.ArchName] || removeSet[bin.ArchName] {
				continue
			}
			hasBin, err := m.Store.HasBinaryAnyBackend(bin.BinaryName)
			if err != nil {
				return ReconciliationPlan{}, err
			}
			if hasBin {
				continue
			}
			hasPkg, err := m.Store.HasPackageAnyBackend(bin.ArchName)
			if err != nil {
				return ReconciliationPlan{}, err
			}
			if !hasPkg {
				installParitySet[bin.ArchName] = true
			}
		}
	}

	// Schedule ghost-dependency cleanup for unneeded local parity packages.
	for _, lp := range localPkgs {
		if !lp.IsParitySync || lp.IsExplicit || len(lp.Parents) > 0 {
			continue
		}
		if intent, ok := intentByPkg[lp.ArchName]; ok && intent.State == cache.IntentStateInstalled && activeBuckets[intent.BucketID] {
			continue
		}
		if !neededParityPkgs[lp.ArchName] {
			removeSet[lp.ArchName] = true
		}
	}

	return ReconciliationPlan{
		InstallExplicit: sortedKeys(installExplicitSet),
		InstallParity:   sortedKeys(installParitySet),
		Remove:          sortedKeys(removeSet),
	}, nil
}

func bucketTargetsMachine(machines []string, machineID string) bool {
	return slices.Contains(machines, cache.GlobalMachineWildcard) || slices.Contains(machines, machineID)
}

func peerSharesSyncBinBucket(peerID string, activeSyncBinBuckets map[string][]string) bool {
	for _, machines := range activeSyncBinBuckets {
		if bucketTargetsMachine(machines, peerID) {
			return true
		}
	}
	return false
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
