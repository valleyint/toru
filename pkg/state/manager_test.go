package state

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"testing"

	"toru/pkg/cache"
)

func newTestPeer(t *testing.T, machineID string, backends []string) *Manager {
	t.Helper()
	store, err := cache.NewStore(filepath.Join(t.TempDir(), machineID+".db"))
	if err != nil {
		t.Fatalf("NewStore(%s) failed: %v", machineID, err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("Close(%s) failed: %v", machineID, err)
		}
	})
	return NewManager(store, machineID, backends)
}

func TestCalculateBinaryDiff(t *testing.T) {
	before := []string{"gcc", "make"}
	after := []string{"gcc", "make", "htop", "neovim"}

	diff := CalculateBinaryDiff(before, after)
	want := []string{"htop", "neovim"}
	if !reflect.DeepEqual(diff, want) {
		t.Errorf("CalculateBinaryDiff = %v, want %v", diff, want)
	}
}

func TestP2PSyncLamportConvergenceAndBucketIsolation(t *testing.T) {
	peerA := newTestPeer(t, "arch-desktop", []string{"yay"})
	peerB := newTestPeer(t, "nix-laptop", []string{"lix"})

	// Peer A has an implicit local default bucket and a shared "dev" bucket.
	defA, err := peerA.Store.EnsureDefaultBucket("arch-desktop")
	if err != nil {
		t.Fatalf("EnsureDefaultBucket(A) failed: %v", err)
	}
	if _, err := peerB.Store.EnsureDefaultBucket("nix-laptop"); err != nil {
		t.Fatalf("EnsureDefaultBucket(B) failed: %v", err)
	}

	c1, _ := peerA.Store.NextClock()
	_ = peerA.Store.SaveBucket(cache.Bucket{
		ID:       "dev",
		Name:     "dev",
		Machines: []string{"arch-desktop", "nix-laptop"},
		Clock:    c1,
		Author:   "arch-desktop",
	})
	_ = peerA.Store.SaveTranslation("neovim", "nix_unstable", "neovim-unwrapped", "neovim")

	// systemd stays in arch-desktop:default (local); neovim goes into shared dev.
	c2, _ := peerA.Store.NextClock()
	_ = peerA.Store.SetPackageIntent(cache.PackageIntent{
		ArchName: "systemd",
		BucketID: defA.ID,
		State:    cache.IntentStateInstalled,
		Clock:    c2,
		Author:   "arch-desktop",
	})
	c3, _ := peerA.Store.NextClock()
	_ = peerA.Store.SetPackageIntent(cache.PackageIntent{
		ArchName: "neovim",
		BucketID: "dev",
		State:    cache.IntentStateInstalled,
		Clock:    c3,
		Author:   "arch-desktop",
	})
	_ = peerA.Store.MarkInstalled("systemd", "yay", true, false)
	_ = peerA.Store.MarkInstalled("neovim", "yay", true, false)
	_, _ = peerA.BuildSnapshot()

	srvA := httptest.NewServer(peerA.Handler())
	defer srvA.Close()

	if err := peerB.SyncWithPeer(context.Background(), srvA.URL); err != nil {
		t.Fatalf("SyncWithPeer(B -> A) failed: %v", err)
	}

	// Verify translation propagated from A to B.
	trans, master, err := peerB.Store.GetTranslation("neovim", "nix_unstable")
	if err != nil || trans != "neovim-unwrapped" || master != "neovim" {
		t.Fatalf("Peer B translation = (%q, %q, %v), want (neovim-unwrapped, neovim, nil)", trans, master, err)
	}

	// Peer B should install neovim (shared dev) and ignore systemd (arch-desktop:default).
	planB, err := peerB.ComputePlan()
	if err != nil {
		t.Fatalf("ComputePlan(B) failed: %v", err)
	}
	if !reflect.DeepEqual(planB.InstallExplicit, []string{"neovim"}) {
		t.Errorf("planB.InstallExplicit = %v, want [neovim]", planB.InstallExplicit)
	}
	if len(planB.Remove) != 0 {
		t.Errorf("planB.Remove = %v, want empty", planB.Remove)
	}

	// Peer B installs neovim, then later removes it (advancing Lamport clock past A).
	_ = peerB.Store.MarkInstalled("neovim", "lix", true, false)
	cRemove, _ := peerB.Store.NextClock()
	_ = peerB.Store.SetPackageIntent(cache.PackageIntent{
		ArchName: "neovim",
		BucketID: "dev",
		State:    cache.IntentStateRemoved,
		Clock:    cRemove,
		Author:   "nix-laptop",
	})
	_, _ = peerB.BuildSnapshot()

	if err := peerB.SyncWithPeer(context.Background(), srvA.URL); err != nil {
		t.Fatalf("second SyncWithPeer(B -> A) failed: %v", err)
	}

	planA, err := peerA.ComputePlan()
	if err != nil {
		t.Fatalf("ComputePlan(A) failed: %v", err)
	}
	if !reflect.DeepEqual(planA.Remove, []string{"neovim"}) {
		t.Errorf("planA.Remove = %v, want [neovim]", planA.Remove)
	}
}

func TestGhostDependencyPrevention(t *testing.T) {
	peerX := newTestPeer(t, "arch-x", []string{"yay"})
	peerY := newTestPeer(t, "nix-y", []string{"lix"})

	sharedBucket := cache.Bucket{
		ID:           "shared",
		Name:         "shared",
		Machines:     []string{"arch-x", "nix-y"},
		SyncBinaries: true,
		Clock:        1,
		Author:       "arch-x",
	}
	_ = peerX.Store.SaveBucket(sharedBucket)

	// X installs explicit package "a", which pulls dependency "b" exposing binary "binB".
	_ = peerX.Store.MarkInstalled("a", "yay", true, false)
	_ = peerX.Store.MarkInstalled("b", "yay", false, false)
	_ = peerX.Store.AddDependency("a", "b", "yay")
	_ = peerX.Store.AddBinary("binA", "a", "yay")
	_ = peerX.Store.AddBinary("binB", "b", "yay")
	c1, _ := peerX.Store.NextClock()
	_ = peerX.Store.SetPackageIntent(cache.PackageIntent{
		ArchName: "a",
		BucketID: "shared",
		State:    cache.IntentStateInstalled,
		Clock:    c1,
		Author:   "arch-x",
	})
	_, _ = peerX.BuildSnapshot()

	srvX := httptest.NewServer(peerX.Handler())
	defer srvX.Close()

	// Y syncs from X: should install "a" explicitly and "b" as parity sync.
	if err := peerY.SyncWithPeer(context.Background(), srvX.URL); err != nil {
		t.Fatalf("SyncWithPeer(Y -> X) failed: %v", err)
	}
	planY, err := peerY.ComputePlan()
	if err != nil {
		t.Fatalf("ComputePlan(Y) step 1 failed: %v", err)
	}
	if !reflect.DeepEqual(planY.InstallExplicit, []string{"a"}) {
		t.Errorf("step 1 InstallExplicit = %v, want [a]", planY.InstallExplicit)
	}
	if !reflect.DeepEqual(planY.InstallParity, []string{"b"}) {
		t.Errorf("step 1 InstallParity = %v, want [b]", planY.InstallParity)
	}

	// Simulate Y applying the plan (b is marked IsParitySync=true, NOT explicit).
	_ = peerY.Store.MarkInstalled("a", "lix", true, false)
	_ = peerY.Store.AddBinary("binA", "a", "lix")
	_ = peerY.Store.MarkInstalled("b", "lix", false, true)
	_ = peerY.Store.AddBinary("binB", "b", "lix")
	_, _ = peerY.BuildSnapshot()

	// X removes "a" and its unneeded dependency "b".
	_ = peerX.Store.RemovePackage("a", "yay")
	_ = peerX.Store.RemovePackage("b", "yay")
	c2, _ := peerX.Store.NextClock()
	_ = peerX.Store.SetPackageIntent(cache.PackageIntent{
		ArchName: "a",
		BucketID: "shared",
		State:    cache.IntentStateRemoved,
		Clock:    c2,
		Author:   "arch-x",
	})
	_, _ = peerX.BuildSnapshot()

	// Y syncs with X before cleaning up; verify X does NOT reinstall b from Y's parity snapshot.
	if err := peerY.SyncWithPeer(context.Background(), srvX.URL); err != nil {
		t.Fatalf("SyncWithPeer(Y -> X) step 2 failed: %v", err)
	}

	planX, err := peerX.ComputePlan()
	if err != nil {
		t.Fatalf("ComputePlan(X) failed: %v", err)
	}
	if len(planX.InstallExplicit) != 0 || len(planX.InstallParity) != 0 {
		t.Errorf("X must not reinstall ghost package b; got planX=%+v", planX)
	}

	// Y must schedule removal of both "a" and parity package "b".
	planY, err = peerY.ComputePlan()
	if err != nil {
		t.Fatalf("ComputePlan(Y) step 2 failed: %v", err)
	}
	if !reflect.DeepEqual(planY.Remove, []string{"a", "b"}) {
		t.Errorf("step 2 planY.Remove = %v, want [a b]", planY.Remove)
	}
}

func TestMultiBackendParityDeduplication(t *testing.T) {
	peerArch := newTestPeer(t, "arch-dual", []string{"yay", "lix"})
	peerNix := newTestPeer(t, "nix-peer", []string{"lix"})

	_ = peerNix.Store.SaveBucket(cache.Bucket{
		ID:           "dev",
		Name:         "dev",
		Machines:     []string{"arch-dual", "nix-peer"},
		SyncBinaries: true,
		Clock:        1,
		Author:       "nix-peer",
	})
	_ = peerNix.Store.MarkInstalled("gcc", "lix", false, false)
	_ = peerNix.Store.AddBinary("gcc", "gcc", "lix")
	_, _ = peerNix.BuildSnapshot()

	// arch-dual already has gcc provided by yay.
	_ = peerArch.Store.MarkInstalled("gcc", "yay", false, false)
	_ = peerArch.Store.AddBinary("gcc", "gcc", "yay")

	srvNix := httptest.NewServer(peerNix.Handler())
	defer srvNix.Close()

	if err := peerArch.SyncWithPeer(context.Background(), srvNix.URL); err != nil {
		t.Fatalf("SyncWithPeer failed: %v", err)
	}
	plan, err := peerArch.ComputePlan()
	if err != nil {
		t.Fatalf("ComputePlan failed: %v", err)
	}
	if len(plan.InstallParity) != 0 {
		t.Errorf("expected no parity install when yay already provides gcc; got %v", plan.InstallParity)
	}
}
