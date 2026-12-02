// Command torud is Toru's passive peer-to-peer synchronization daemon.
//
// It reads ~/.config/toru/config.json, opens ~/.toru.db, and serves /v1/sync
// and /v1/state over the configured listen address and local Unix socket.
// It never installs or removes packages on its own; reconciliation runs when
// the user invokes toru -Syu.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"toru/pkg/backend"
	"toru/pkg/backend/lix"
	"toru/pkg/backend/yay"
	"toru/pkg/cache"
	"toru/pkg/state"
)

func init() {
	backend.Register(lix.New())
	backend.Register(yay.New())
}

func main() {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error resolving home directory: %v\n", err)
		os.Exit(1)
	}

	store, err := cache.NewStore(filepath.Join(homeDir, ".toru.db"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error initializing store: %v\n", err)
		os.Exit(1)
	}
	defer store.Close()

	hostname, err := os.Hostname()
	if err != nil || hostname == "" {
		hostname = "localhost"
	}

	cfgPath, err := backend.DefaultConfigPath()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error resolving config path: %v\n", err)
		os.Exit(1)
	}
	cfg, err := backend.LoadMachineConfig(cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error loading config: %v\n", err)
		os.Exit(1)
	}
	if err := backend.ReconcileConfigBuckets(store, hostname, &cfg); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: failed to reconcile config buckets: %v\n", err)
	}

	mgr := state.NewManager(store, hostname, cfg.Backends)
	sockPath := filepath.Join(homeDir, ".config", "toru", "toru.sock")

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	fmt.Printf("torud listening on %s (unix: %s)\n", cfg.Listen, sockPath)
	if err := mgr.ServeDaemon(ctx, cfg.Listen, sockPath); err != nil {
		fmt.Fprintf(os.Stderr, "torud exited with error: %v\n", err)
		os.Exit(1)
	}
}
