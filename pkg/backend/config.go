package backend

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"toru/pkg/cache"
)

// DefaultListenAddr is the default TCP address for Toru's peer sync listener.
const DefaultListenAddr = ":7474"

// MachineConfig holds the per-machine backend priority order, subscribed
// bucket IDs, and peer sync network settings stored in ~/.config/toru/config.json.
type MachineConfig struct {
	Backends []string `json:"backends"`
	Buckets  []string `json:"buckets"`
	Listen   string   `json:"listen,omitempty"`
	Peers    []string `json:"peers,omitempty"`
}

// DefaultConfigPath returns ~/.config/toru/config.json for the current user.
func DefaultConfigPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".config", "toru", "config.json"), nil
}

// LoadMachineConfig reads MachineConfig from path. If path does not exist, it
// returns a default configuration prioritizing lix.
func LoadMachineConfig(path string) (MachineConfig, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return MachineConfig{
			Backends: []string{"lix"},
			Listen:   DefaultListenAddr,
		}, nil
	}
	if err != nil {
		return MachineConfig{}, fmt.Errorf("read machine config: %w", err)
	}

	var cfg MachineConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return MachineConfig{}, fmt.Errorf("parse machine config: %w", err)
	}

	cfg.Backends = dedupePreserveOrder(cfg.Backends)
	cfg.Buckets = dedupePreserveOrder(cfg.Buckets)
	cfg.Peers = dedupePreserveOrder(cfg.Peers)

	if len(cfg.Backends) == 0 {
		cfg.Backends = []string{"lix"}
	}
	if cfg.Listen == "" {
		cfg.Listen = DefaultListenAddr
	}
	for _, b := range cfg.Backends {
		if _, err := Get(b); err != nil {
			return MachineConfig{}, fmt.Errorf("invalid backend in config: %w", err)
		}
	}

	return cfg, nil
}

// SaveMachineConfig writes cfg as formatted JSON to path, creating parent
// directories as needed.
func SaveMachineConfig(path string, cfg MachineConfig) error {
	cfg.Backends = dedupePreserveOrder(cfg.Backends)
	cfg.Buckets = dedupePreserveOrder(cfg.Buckets)
	cfg.Peers = dedupePreserveOrder(cfg.Peers)
	if cfg.Listen == "" {
		cfg.Listen = DefaultListenAddr
	}

	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal machine config: %w", err)
	}
	return os.WriteFile(path, append(data, '\n'), 0644)
}

// ReconcileConfigBuckets aligns machineID's bucket memberships in store with
// cfg.Buckets. Buckets added in cfg subscribe machineID (creating new buckets
// implicitly locally); buckets omitted from cfg unsubscribe machineID.
func ReconcileConfigBuckets(store *cache.Store, machineID string, cfg *MachineConfig) error {
	defBucket, err := store.EnsureDefaultBucket(machineID)
	if err != nil {
		return err
	}

	if len(cfg.Buckets) == 0 {
		cfg.Buckets = []string{defBucket.ID}
	}

	desired := make(map[string]bool, len(cfg.Buckets))
	for _, id := range cfg.Buckets {
		if id == "" {
			continue
		}
		desired[id] = true
		b, err := store.GetBucket(id)
		if errors.Is(err, cache.ErrNotFound) {
			clock, cerr := store.NextClock()
			if cerr != nil {
				return cerr
			}
			b = cache.Bucket{
				ID:       id,
				Name:     id,
				Machines: []string{machineID},
				Clock:    clock,
				Author:   machineID,
			}
			if err := store.SaveBucket(b); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if !slices.Contains(b.Machines, machineID) && !slices.Contains(b.Machines, cache.GlobalMachineWildcard) {
			clock, cerr := store.NextClock()
			if cerr != nil {
				return cerr
			}
			b.Machines = append(b.Machines, machineID)
			slices.Sort(b.Machines)
			b.Clock = clock
			b.Author = machineID
			if err := store.SaveBucket(b); err != nil {
				return err
			}
		}
	}

	allBuckets, err := store.ListBuckets()
	if err != nil {
		return err
	}
	for _, b := range allBuckets {
		if desired[b.ID] {
			continue
		}
		idx := slices.Index(b.Machines, machineID)
		if idx == -1 {
			continue
		}
		clock, cerr := store.NextClock()
		if cerr != nil {
			return cerr
		}
		b.Machines = slices.Delete(b.Machines, idx, idx+1)
		b.Clock = clock
		b.Author = machineID
		if err := store.SaveBucket(b); err != nil {
			return err
		}
	}

	return nil
}

// ResolveBackend selects the backend to use for archName. When explicitBackend
// is non-empty, it takes precedence; otherwise priority is walked in order and
// the first registered backend accepted by canHandle (if non-nil) is returned.
func ResolveBackend(explicitBackend, archName string, priority []string, canHandle func(backendName, archName string) bool) (string, error) {
	if explicitBackend != "" {
		if _, err := Get(explicitBackend); err != nil {
			return "", err
		}
		return explicitBackend, nil
	}

	for _, name := range priority {
		if _, err := Get(name); err != nil {
			continue
		}
		if canHandle == nil || canHandle(name, archName) {
			return name, nil
		}
	}

	return "", fmt.Errorf("no backend in priority list %v can handle package %q", priority, archName)
}

func dedupePreserveOrder(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, item := range in {
		if item == "" || seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	return out
}
