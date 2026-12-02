package cache

import (
	"errors"
	"path/filepath"
	"reflect"
	"testing"
)

func setupTestStore(t *testing.T) *Store {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "toru-test.db")
	store, err := NewStore(dbPath)
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("Close failed: %v", err)
		}
	})
	return store
}

func TestTranslationCache(t *testing.T) {
	s := setupTestStore(t)

	trans, master, err := s.GetTranslation("neovim", "nix_unstable")
	if err != nil {
		t.Fatalf("expected nil error on miss, got %v", err)
	}
	if trans != "" || master != "" {
		t.Errorf("expected empty strings on miss, got %q %q", trans, master)
	}

	if err := s.SaveTranslation("neovim", "nix_unstable", "neovim-unwrapped", "neovim"); err != nil {
		t.Fatalf("SaveTranslation failed: %v", err)
	}

	trans, master, err = s.GetTranslation("neovim", "nix_unstable")
	if err != nil {
		t.Fatalf("GetTranslation failed: %v", err)
	}
	if trans != "neovim-unwrapped" || master != "neovim" {
		t.Errorf("got (%q, %q), want (neovim-unwrapped, neovim)", trans, master)
	}

	all, err := s.ListTranslations()
	if err != nil {
		t.Fatalf("ListTranslations failed: %v", err)
	}
	if len(all) != 1 {
		t.Errorf("len(ListTranslations) = %d, want 1", len(all))
	}
}

func TestDependencyLifecycle(t *testing.T) {
	s := setupTestStore(t)

	if err := s.MarkInstalled("htop", "lix", true, false); err != nil {
		t.Fatalf("MarkInstalled parent failed: %v", err)
	}
	if err := s.MarkInstalled("ncurses", "lix", false, false); err != nil {
		t.Fatalf("MarkInstalled child failed: %v", err)
	}
	if err := s.AddDependency("htop", "ncurses", "lix"); err != nil {
		t.Fatalf("AddDependency failed: %v", err)
	}
	if err := s.AddBinary("htop", "htop", "lix"); err != nil {
		t.Fatalf("AddBinary failed: %v", err)
	}

	// Re-marking installed should preserve existing parent links.
	if err := s.MarkInstalled("ncurses", "lix", false, false); err != nil {
		t.Fatalf("MarkInstalled update failed: %v", err)
	}

	isOrphan, err := s.IsOrphan("ncurses", "lix")
	if err != nil {
		t.Fatalf("IsOrphan failed: %v", err)
	}
	if isOrphan {
		t.Errorf("expected ncurses not to be an orphan while htop depends on it")
	}

	if err := s.RemovePackage("htop", "lix"); err != nil {
		t.Fatalf("RemovePackage failed: %v", err)
	}

	isOrphan, err = s.IsOrphan("ncurses", "lix")
	if err != nil {
		t.Fatalf("IsOrphan after remove failed: %v", err)
	}
	if !isOrphan {
		t.Errorf("expected ncurses to become an orphan after htop was removed")
	}

	hasBin, err := s.HasBinaryAnyBackend("htop")
	if err != nil {
		t.Fatalf("HasBinaryAnyBackend failed: %v", err)
	}
	if hasBin {
		t.Errorf("expected htop binary to be removed on RemovePackage")
	}
}

func TestBucketsAndEffectiveMachines(t *testing.T) {
	s := setupTestStore(t)

	def, err := s.EnsureDefaultBucket("arch-desktop")
	if err != nil {
		t.Fatalf("EnsureDefaultBucket failed: %v", err)
	}
	if def.ID != "arch-desktop:default" {
		t.Errorf("default bucket ID = %q, want arch-desktop:default", def.ID)
	}

	active, err := s.ActiveBucketID()
	if err != nil {
		t.Fatalf("ActiveBucketID failed: %v", err)
	}
	if active != def.ID {
		t.Errorf("ActiveBucketID = %q, want %q", active, def.ID)
	}

	rust := Bucket{
		ID:       "arch-desktop:rust",
		Name:     "rust",
		Machines: []string{"arch-desktop"},
	}
	dev := Bucket{
		ID:       "dev",
		Name:     "dev",
		Machines: []string{"nix-laptop"},
		Includes: []string{"arch-desktop:rust"},
	}
	if err := s.SaveBucket(rust); err != nil {
		t.Fatalf("SaveBucket rust failed: %v", err)
	}
	if err := s.SaveBucket(dev); err != nil {
		t.Fatalf("SaveBucket dev failed: %v", err)
	}

	// EffectiveMachines for rust should inherit nix-laptop from parent dev.
	machines, err := s.EffectiveMachines("arch-desktop:rust")
	if err != nil {
		t.Fatalf("EffectiveMachines failed: %v", err)
	}
	want := []string{"arch-desktop", "nix-laptop"}
	if !reflect.DeepEqual(machines, want) {
		t.Errorf("EffectiveMachines = %v, want %v", machines, want)
	}

	// Cycle in Includes should still terminate and resolve wildcard cleanly.
	global := Bucket{
		ID:       "global",
		Name:     "global",
		Machines: []string{GlobalMachineWildcard},
		Includes: []string{"dev"},
	}
	dev.Includes = append(dev.Includes, "global")
	if err := s.SaveBucket(global); err != nil {
		t.Fatalf("SaveBucket global failed: %v", err)
	}
	if err := s.SaveBucket(dev); err != nil {
		t.Fatalf("SaveBucket dev cycle failed: %v", err)
	}

	machines, err = s.EffectiveMachines("arch-desktop:rust")
	if err != nil {
		t.Fatalf("EffectiveMachines with cycle failed: %v", err)
	}
	if !reflect.DeepEqual(machines, []string{GlobalMachineWildcard}) {
		t.Errorf("EffectiveMachines with global ancestor = %v, want [*]", machines)
	}

	if err := s.SetActiveBucket("dev"); err != nil {
		t.Fatalf("SetActiveBucket failed: %v", err)
	}
	active, _ = s.ActiveBucketID()
	if active != "dev" {
		t.Errorf("ActiveBucketID = %q, want dev", active)
	}
	if err := s.SetActiveBucket("nonexistent"); !errors.Is(err, ErrNotFound) {
		t.Errorf("expected ErrNotFound for nonexistent bucket, got %v", err)
	}
}

func TestPackageIntentAndMoveBucket(t *testing.T) {
	s := setupTestStore(t)

	if _, err := s.EnsureDefaultBucket("arch-desktop"); err != nil {
		t.Fatalf("EnsureDefaultBucket failed: %v", err)
	}
	if err := s.SaveBucket(Bucket{ID: "dev", Name: "dev", Machines: []string{"arch-desktop", "nix-laptop"}}); err != nil {
		t.Fatalf("SaveBucket failed: %v", err)
	}

	c1, err := s.NextClock()
	if err != nil {
		t.Fatalf("NextClock failed: %v", err)
	}
	err = s.SetPackageIntent(PackageIntent{
		ArchName: "neovim",
		BucketID: "arch-desktop:default",
		State:    IntentStateInstalled,
		Clock:    c1,
		Author:   "arch-desktop",
	})
	if err != nil {
		t.Fatalf("SetPackageIntent failed: %v", err)
	}

	moved, err := s.MovePackageBucket("neovim", "dev", "arch-desktop")
	if err != nil {
		t.Fatalf("MovePackageBucket failed: %v", err)
	}
	if moved.BucketID != "dev" || moved.Clock <= c1 {
		t.Errorf("unexpected moved intent: %+v (prev clock %d)", moved, c1)
	}

	inDev, err := s.ListPackageIntentsByBucket("dev")
	if err != nil {
		t.Fatalf("ListPackageIntentsByBucket failed: %v", err)
	}
	if len(inDev) != 1 || inDev[0].ArchName != "neovim" {
		t.Errorf("ListPackageIntentsByBucket(dev) = %+v, want [neovim]", inDev)
	}
}

func TestMultiBackendDeduplicationAndSnapshots(t *testing.T) {
	s := setupTestStore(t)

	if err := s.MarkInstalled("gcc", "yay", false, false); err != nil {
		t.Fatalf("MarkInstalled yay gcc failed: %v", err)
	}
	if err := s.MarkInstalled("ripgrep", "lix", false, true); err != nil {
		t.Fatalf("MarkInstalled lix ripgrep failed: %v", err)
	}
	if err := s.AddBinary("gcc", "gcc", "yay"); err != nil {
		t.Fatalf("AddBinary gcc failed: %v", err)
	}

	hasPkg, err := s.HasPackageAnyBackend("gcc")
	if err != nil || !hasPkg {
		t.Fatalf("HasPackageAnyBackend(gcc) = (%v, %v), want (true, nil)", hasPkg, err)
	}
	hasBin, err := s.HasBinaryAnyBackend("gcc")
	if err != nil || !hasBin {
		t.Fatalf("HasBinaryAnyBackend(gcc) = (%v, %v), want (true, nil)", hasBin, err)
	}

	parity, err := s.ListParityPackages()
	if err != nil {
		t.Fatalf("ListParityPackages failed: %v", err)
	}
	if len(parity) != 1 || parity[0].ArchName != "ripgrep" {
		t.Errorf("ListParityPackages = %+v, want [ripgrep]", parity)
	}

	if err := s.ObserveClock(42); err != nil {
		t.Fatalf("ObserveClock failed: %v", err)
	}
	next, err := s.NextClock()
	if err != nil || next != 43 {
		t.Fatalf("NextClock after ObserveClock(42) = (%d, %v), want (43, nil)", next, err)
	}

	seq, err := s.NextSnapshotSeq()
	if err != nil || seq != 1 {
		t.Fatalf("NextSnapshotSeq = (%d, %v), want (1, nil)", seq, err)
	}

	snap := PeerSnapshot{
		MachineID:      "nix-laptop",
		ActiveBackends: []string{"lix"},
		SnapshotSeq:    seq,
		Installed:      []InstalledRef{{ArchName: "ripgrep", Backend: "lix", IsParitySync: true}},
		PathBinaries:   []BinaryRef{{BinaryName: "rg", ArchName: "ripgrep", Backend: "lix"}},
	}
	if err := s.SavePeerSnapshot(snap); err != nil {
		t.Fatalf("SavePeerSnapshot failed: %v", err)
	}
	gotSnap, err := s.GetPeerSnapshot("nix-laptop")
	if err != nil {
		t.Fatalf("GetPeerSnapshot failed: %v", err)
	}
	if len(gotSnap.ActiveBackends) != 1 || len(gotSnap.PathBinaries) != 1 {
		t.Errorf("unexpected peer snapshot: %+v", gotSnap)
	}
}
