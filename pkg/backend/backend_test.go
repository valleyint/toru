package backend_test

import (
	"path/filepath"
	"reflect"
	"testing"

	"toru/pkg/backend"
	"toru/pkg/backend/lix"
	"toru/pkg/backend/yay"
	"toru/pkg/cache"
	"toru/pkg/cli"
)

type stubRunner struct {
	name string
	pkgs []backend.AdoptedPackage
}

func (s *stubRunner) Execute(*cli.ParsedCommand) error         { return nil }
func (s *stubRunner) Inventory() ([]backend.AdoptedPackage, error) { return s.pkgs, nil }
func (s *stubRunner) Name() string                             { return s.name }

func TestBackendRegistry(t *testing.T) {
	backend.Register(lix.New())
	backend.Register(yay.New())

	if _, err := backend.Get("lix"); err != nil {
		t.Fatalf("expected lix backend to be registered, got error: %v", err)
	}
	if _, err := backend.Get("yay"); err != nil {
		t.Fatalf("expected yay backend to be registered, got error: %v", err)
	}
	if _, err := backend.Get("nix"); err == nil {
		t.Fatalf("expected legacy nix backend not to be registered")
	}
	if _, err := backend.Get("unknown"); err == nil {
		t.Fatalf("expected error for unknown backend, got nil")
	}
}

func TestMachineConfigAndReconcileBuckets(t *testing.T) {
	backend.Register(lix.New())
	backend.Register(yay.New())

	cfgPath := filepath.Join(t.TempDir(), "config.json")

	// Missing file falls back to lix.
	cfg, err := backend.LoadMachineConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadMachineConfig missing file failed: %v", err)
	}
	if !reflect.DeepEqual(cfg.Backends, []string{"lix"}) || cfg.Listen != backend.DefaultListenAddr {
		t.Errorf("default config = %+v, want Backends=[lix] Listen=%s", cfg, backend.DefaultListenAddr)
	}

	// Save custom priority, buckets, listen port, and peers, then reload.
	want := backend.MachineConfig{
		Backends: []string{"yay", "lix", "yay"},
		Buckets:  []string{"arch:default", "dev", "dev"},
		Listen:   ":8080",
		Peers:    []string{"http://100.64.0.2:7474", "http://100.64.0.2:7474"},
	}
	if err := backend.SaveMachineConfig(cfgPath, want); err != nil {
		t.Fatalf("SaveMachineConfig failed: %v", err)
	}
	cfg, err = backend.LoadMachineConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadMachineConfig reload failed: %v", err)
	}
	if !reflect.DeepEqual(cfg.Backends, []string{"yay", "lix"}) {
		t.Errorf("reloaded Backends = %v, want [yay lix]", cfg.Backends)
	}
	if !reflect.DeepEqual(cfg.Buckets, []string{"arch:default", "dev"}) {
		t.Errorf("reloaded Buckets = %v, want [arch:default dev]", cfg.Buckets)
	}
	if cfg.Listen != ":8080" || !reflect.DeepEqual(cfg.Peers, []string{"http://100.64.0.2:7474"}) {
		t.Errorf("reloaded Listen/Peers = (%q, %v), want (:8080, [http://100.64.0.2:7474])", cfg.Listen, cfg.Peers)
	}

	store, err := cache.NewStore(filepath.Join(t.TempDir(), "toru.db"))
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}
	defer store.Close()

	// Reconcile adds arch to both arch:default and dev.
	if err := backend.ReconcileConfigBuckets(store, "arch", &cfg); err != nil {
		t.Fatalf("ReconcileConfigBuckets failed: %v", err)
	}
	devBucket, err := store.GetBucket("dev")
	if err != nil {
		t.Fatalf("GetBucket(dev) failed: %v", err)
	}
	if !reflect.DeepEqual(devBucket.Machines, []string{"arch"}) {
		t.Errorf("dev.Machines = %v, want [arch]", devBucket.Machines)
	}

	// Removing dev from config unsubscribes arch from dev.
	cfg.Buckets = []string{"arch:default"}
	if err := backend.ReconcileConfigBuckets(store, "arch", &cfg); err != nil {
		t.Fatalf("ReconcileConfigBuckets unsubscribe failed: %v", err)
	}
	devBucket, err = store.GetBucket("dev")
	if err != nil {
		t.Fatalf("GetBucket(dev) after unsubscribe failed: %v", err)
	}
	if len(devBucket.Machines) != 0 {
		t.Errorf("dev.Machines after unsubscribe = %v, want empty", devBucket.Machines)
	}
}

func TestResolveBackend(t *testing.T) {
	backend.Register(lix.New())
	backend.Register(yay.New())

	got, err := backend.ResolveBackend("yay", "neovim", []string{"lix", "yay"}, nil)
	if err != nil || got != "yay" {
		t.Fatalf("explicit ResolveBackend = (%q, %v), want (yay, nil)", got, err)
	}

	got, err = backend.ResolveBackend("", "aur-only", []string{"lix", "yay"}, func(b, pkg string) bool {
		return b == "yay"
	})
	if err != nil || got != "yay" {
		t.Fatalf("fallback ResolveBackend = (%q, %v), want (yay, nil)", got, err)
	}
}

func TestAdoptAll(t *testing.T) {
	backend.Register(&stubRunner{
		name: "yay",
		pkgs: []backend.AdoptedPackage{
			{ArchName: "htop", Backend: "yay", IsExplicit: true, Binaries: []string{"htop"}},
			{ArchName: "ncurses", Backend: "yay", IsExplicit: false, Parents: []string{"htop"}},
		},
	})
	backend.Register(&stubRunner{
		name: "lix",
		pkgs: []backend.AdoptedPackage{
			{ArchName: "ripgrep", Backend: "lix", IsExplicit: true, Binaries: []string{"rg"}},
		},
	})
	defer func() {
		backend.Register(lix.New())
		backend.Register(yay.New())
	}()

	store, err := cache.NewStore(filepath.Join(t.TempDir(), "toru.db"))
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}
	defer store.Close()

	report, err := backend.AdoptAll(store, "arch-box", []string{"yay", "lix"})
	if err != nil {
		t.Fatalf("AdoptAll failed: %v", err)
	}
	if report.PackagesAdopted != 3 || report.IntentsCreated != 2 || report.BinariesTracked != 2 {
		t.Errorf("unexpected AdoptReport: %+v", report)
	}

	intent, err := store.GetPackageIntent("htop")
	if err != nil {
		t.Fatalf("GetPackageIntent(htop) failed: %v", err)
	}
	if intent.BucketID != "arch-box:default" {
		t.Errorf("htop BucketID = %q, want arch-box:default", intent.BucketID)
	}

	isOrphan, err := store.IsOrphan("ncurses", "yay")
	if err != nil || isOrphan {
		t.Errorf("ncurses IsOrphan = (%v, %v), want (false, nil)", isOrphan, err)
	}
	hasRG, err := store.HasBinaryAnyBackend("rg")
	if err != nil || !hasRG {
		t.Errorf("HasBinaryAnyBackend(rg) = (%v, %v), want (true, nil)", hasRG, err)
	}
}
