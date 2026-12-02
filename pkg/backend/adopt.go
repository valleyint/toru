package backend

import (
	"errors"
	"fmt"

	"toru/pkg/cache"
)

// AdoptReport summarizes the records imported during an AdoptAll scan.
type AdoptReport struct {
	PackagesAdopted int
	IntentsCreated  int
	BinariesTracked int
}

// AdoptAll inventories all backends in priorityBackends and records discovered
// packages, dependency links, and PATH binaries into store. Newly discovered
// explicit packages are assigned to machineID's implicit local default bucket.
func AdoptAll(store *cache.Store, machineID string, priorityBackends []string) (AdoptReport, error) {
	defBucket, err := store.EnsureDefaultBucket(machineID)
	if err != nil {
		return AdoptReport{}, fmt.Errorf("ensure default bucket: %w", err)
	}

	var report AdoptReport
	for _, backendName := range priorityBackends {
		runner, err := Get(backendName)
		if err != nil {
			return report, err
		}

		pkgs, err := runner.Inventory()
		if err != nil {
			return report, fmt.Errorf("inventory %s: %w", backendName, err)
		}

		for _, p := range pkgs {
			if err := store.MarkInstalled(p.ArchName, p.Backend, p.IsExplicit, false); err != nil {
				return report, err
			}
			report.PackagesAdopted++

			for _, bin := range p.Binaries {
				if err := store.AddBinary(bin, p.ArchName, p.Backend); err != nil {
					return report, err
				}
				report.BinariesTracked++
			}
		}

		for _, p := range pkgs {
			for _, parent := range p.Parents {
				if err := store.AddDependency(parent, p.ArchName, p.Backend); err != nil {
					return report, err
				}
			}
		}

		for _, p := range pkgs {
			if !p.IsExplicit {
				continue
			}
			_, err := store.GetPackageIntent(p.ArchName)
			if err == nil {
				continue
			}
			if !errors.Is(err, cache.ErrNotFound) {
				return report, err
			}
			clock, err := store.NextClock()
			if err != nil {
				return report, err
			}
			intent := cache.PackageIntent{
				ArchName: p.ArchName,
				BucketID: defBucket.ID,
				State:    cache.IntentStateInstalled,
				Clock:    clock,
				Author:   machineID,
			}
			if err := store.SetPackageIntent(intent); err != nil {
				return report, err
			}
			report.IntentsCreated++
		}
	}

	return report, nil
}
