// Command toru is a Pacman-compatible CLI wrapper that translates Arch Linux
// package names via Repology, executes operations through lix or yay, and
// synchronizes architectureless package buckets across peers.
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"toru/pkg/backend"
	"toru/pkg/backend/lix"
	"toru/pkg/backend/yay"
	"toru/pkg/cache"
	"toru/pkg/cli"
	"toru/pkg/repology"
	"toru/pkg/state"
)

func init() {
	backend.Register(lix.New())
	backend.Register(yay.New())
}

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	cmd, err := cli.Parse(os.Args[1:])
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error parsing arguments: %v\n", err)
		os.Exit(1)
	}

	if cmd.Modifiers.Help && cmd.Operation == cli.OpUnknown {
		printUsage()
		os.Exit(0)
	}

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

	activeBucketID, err := store.ActiveBucketID()
	if err != nil || activeBucketID == "" {
		activeBucketID = cache.DefaultBucketID(hostname)
	}

	repoClient := repology.NewClient("toru/1.0 (https://github.com/toru/toru)")
	stateManager := state.NewManager(store, hostname, cfg.Backends)

	if cmd.Operation == cli.OpBucket {
		if err := handleBucketCommand(store, cfgPath, &cfg, hostname, activeBucketID, cmd); err != nil {
			fmt.Fprintf(os.Stderr, "Bucket operation failed: %v\n", err)
			os.Exit(1)
		}
		_, _ = stateManager.BuildSnapshot()
		return
	}

	if cmd.Operation == cli.OpDatabase && len(cmd.Targets) > 0 {
		if err := handleDatabaseMove(store, cfgPath, &cfg, hostname, activeBucketID, cmd); err != nil {
			fmt.Fprintf(os.Stderr, "Database bucket transfer failed: %v\n", err)
			os.Exit(1)
		}
		_, _ = stateManager.BuildSnapshot()
		return
	}

	if cmd.Operation == cli.OpSync && len(cmd.Targets) > 0 {
		if err := ensureTargetBuckets(store, cfgPath, &cfg, hostname, cmd.TargetBuckets); err != nil {
			fmt.Fprintf(os.Stderr, "%v\n", err)
			os.Exit(1)
		}
	}

	selectedBackend, err := selectBackend(cmd, cfg.Backends)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error selecting backend: %v\n", err)
		os.Exit(1)
	}
	cmd.Backend = selectedBackend

	runner, err := backend.Get(cmd.Backend)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error loading backend: %v\n", err)
		os.Exit(1)
	}

	archTargets := slices.Clone(cmd.Targets)
	if len(cmd.Targets) > 0 && cmd.Backend == "lix" {
		translated, err := translateTargets(store, repoClient, cmd.Targets)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		cmd.Targets = translated
	}

	var beforeBins []string
	if cmd.Operation == cli.OpSync || cmd.Operation == cli.OpRemove {
		beforeBins, _ = state.GetEnvironmentBinaries(cmd.Backend)
	}

	if err := runner.Execute(cmd); err != nil {
		fmt.Fprintf(os.Stderr, "Execution failed: %v\n", err)
		os.Exit(1)
	}

	if cmd.Operation == cli.OpSync && len(archTargets) > 0 {
		afterBins, _ := state.GetEnvironmentBinaries(cmd.Backend)
		newBins := state.CalculateBinaryDiff(beforeBins, afterBins)

		for _, target := range archTargets {
			bucketID := activeBucketID
			if explicit, ok := cmd.TargetBuckets[target]; ok && explicit != "" {
				bucketID = explicit
			}
			_ = store.MarkInstalled(target, cmd.Backend, true, false)
			if clock, err := store.NextClock(); err == nil {
				_ = store.SetPackageIntent(cache.PackageIntent{
					ArchName: target,
					BucketID: bucketID,
					State:    cache.IntentStateInstalled,
					Clock:    clock,
					Author:   hostname,
				})
			}
			for _, bin := range newBins {
				_ = store.AddBinary(bin, target, cmd.Backend)
			}
		}
		_, _ = stateManager.BuildSnapshot()
	} else if cmd.Operation == cli.OpRemove && len(archTargets) > 0 {
		for _, target := range archTargets {
			bucketID := activeBucketID
			if existing, err := store.GetPackageIntent(target); err == nil {
				bucketID = existing.BucketID
			}
			if explicit, ok := cmd.TargetBuckets[target]; ok && explicit != "" {
				bucketID = explicit
			}
			_ = store.RemovePackage(target, cmd.Backend)
			if clock, err := store.NextClock(); err == nil {
				_ = store.SetPackageIntent(cache.PackageIntent{
					ArchName: target,
					BucketID: bucketID,
					State:    cache.IntentStateRemoved,
					Clock:    clock,
					Author:   hostname,
				})
			}
		}
		_, _ = stateManager.BuildSnapshot()
	}

	if cmd.Operation == cli.OpSync && (cmd.Modifiers.SysUpgrade || cmd.Modifiers.Refresh > 0) {
		runUpdateSync(store, repoClient, stateManager, cfg, hostname)
	}
}

func printUsage() {
	fmt.Println("Toru: The Universal Arch Linux Package Wrapper")
	fmt.Println("Usage: toru [--backend=lix|yay] <operation> [targets...]")
	fmt.Println("Bucket operations: -B [bucket], -Ba <bucket> [machine|*], -Br <bucket> [machine], -Bi <child>::<parent>")
}

func selectBackend(cmd *cli.ParsedCommand, priority []string) (string, error) {
	if cmd.BackendExplicit {
		return backend.ResolveBackend(cmd.Backend, "", priority, nil)
	}
	pkg := ""
	if len(cmd.Targets) > 0 {
		pkg = cmd.Targets[0]
	}
	return backend.ResolveBackend("", pkg, priority, nil)
}

func translateTargets(store *cache.Store, repoClient *repology.Client, targets []string) ([]string, error) {
	const targetRepo = "nix_unstable"
	translated := make([]string, 0, len(targets))

	for _, archName := range targets {
		name, _, err := store.GetTranslation(archName, targetRepo)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Warning: cache read error: %v\n", err)
		}
		if name == "" {
			fmt.Printf("=> Translating '%s' via Repology...\n", archName)
			trans, master, err := repoClient.Fetch(archName, targetRepo)
			if err != nil {
				return nil, fmt.Errorf("translation failed for '%s': %w", archName, err)
			}
			name = trans
			if err := store.SaveTranslation(archName, targetRepo, trans, master); err != nil {
				fmt.Fprintf(os.Stderr, "Warning: failed to cache translation: %v\n", err)
			}
		}
		translated = append(translated, name)
	}
	return translated, nil
}

func handleBucketCommand(store *cache.Store, cfgPath string, cfg *backend.MachineConfig, hostname, activeBucketID string, cmd *cli.ParsedCommand) error {
	if cmd.Modifiers.Help {
		printUsage()
		return nil
	}

	switch {
	case cmd.Modifiers.BucketInclude:
		if _, err := store.GetBucket(cmd.IncludeChild); err != nil {
			return fmt.Errorf("child bucket %q: %w", cmd.IncludeChild, err)
		}
		parent, err := store.GetBucket(cmd.IncludeParent)
		if err != nil {
			return fmt.Errorf("parent bucket %q: %w", cmd.IncludeParent, err)
		}
		if !slices.Contains(parent.Includes, cmd.IncludeChild) {
			clock, err := store.NextClock()
			if err != nil {
				return err
			}
			parent.Includes = append(parent.Includes, cmd.IncludeChild)
			slices.Sort(parent.Includes)
			parent.Clock = clock
			parent.Author = hostname
			if err := store.SaveBucket(parent); err != nil {
				return err
			}
		}
		fmt.Printf("Included bucket %q in %q\n", cmd.IncludeChild, cmd.IncludeParent)
		return nil

	case cmd.Modifiers.BucketAdd:
		bucketID := cmd.Targets[0]
		machine := hostname
		if len(cmd.Targets) == 2 {
			machine = cmd.Targets[1]
		}
		b, err := ensureBucketInteractive(store, cfgPath, cfg, hostname, bucketID, os.Stdin, os.Stdout)
		if err != nil {
			return err
		}
		if !slices.Contains(b.Machines, machine) {
			clock, err := store.NextClock()
			if err != nil {
				return err
			}
			b.Machines = append(b.Machines, machine)
			slices.Sort(b.Machines)
			b.Clock = clock
			b.Author = hostname
			if err := store.SaveBucket(b); err != nil {
				return err
			}
		}
		if machine == hostname || machine == cache.GlobalMachineWildcard {
			if !slices.Contains(cfg.Buckets, bucketID) {
				cfg.Buckets = append(cfg.Buckets, bucketID)
				if err := backend.SaveMachineConfig(cfgPath, *cfg); err != nil {
					return err
				}
			}
		}
		fmt.Printf("Added %q to bucket %q\n", machine, bucketID)
		return nil

	case cmd.Modifiers.BucketRemove:
		bucketID := cmd.Targets[0]
		machine := hostname
		if len(cmd.Targets) == 2 {
			machine = cmd.Targets[1]
		}
		b, err := store.GetBucket(bucketID)
		if err != nil {
			return fmt.Errorf("bucket %q: %w", bucketID, err)
		}
		if idx := slices.Index(b.Machines, machine); idx != -1 {
			clock, err := store.NextClock()
			if err != nil {
				return err
			}
			b.Machines = slices.Delete(b.Machines, idx, idx+1)
			b.Clock = clock
			b.Author = hostname
			if err := store.SaveBucket(b); err != nil {
				return err
			}
		}
		if machine == hostname {
			if idx := slices.Index(cfg.Buckets, bucketID); idx != -1 {
				cfg.Buckets = slices.Delete(cfg.Buckets, idx, idx+1)
				if err := backend.SaveMachineConfig(cfgPath, *cfg); err != nil {
					return err
				}
			}
		}
		fmt.Printf("Removed %q from bucket %q\n", machine, bucketID)
		return nil

	default:
		if len(cmd.Targets) == 0 {
			return printBucketTree(store, activeBucketID, os.Stdout)
		}
		bucketID := cmd.Targets[0]
		if _, err := ensureBucketInteractive(store, cfgPath, cfg, hostname, bucketID, os.Stdin, os.Stdout); err != nil {
			return err
		}
		if err := store.SetActiveBucket(bucketID); err != nil {
			return err
		}
		fmt.Printf("Active bucket set to %q\n", bucketID)
		return nil
	}
}

func handleDatabaseMove(store *cache.Store, cfgPath string, cfg *backend.MachineConfig, hostname, activeBucketID string, cmd *cli.ParsedCommand) error {
	if err := ensureTargetBuckets(store, cfgPath, cfg, hostname, cmd.TargetBuckets); err != nil {
		return err
	}
	for _, pkg := range cmd.Targets {
		bucketID := activeBucketID
		if explicit, ok := cmd.TargetBuckets[pkg]; ok && explicit != "" {
			bucketID = explicit
		}
		if _, err := store.MovePackageBucket(pkg, bucketID, hostname); err != nil {
			return fmt.Errorf("move %s to %s: %w", pkg, bucketID, err)
		}
		fmt.Printf("Moved %q to bucket %q\n", pkg, bucketID)
	}
	return nil
}

func ensureTargetBuckets(store *cache.Store, cfgPath string, cfg *backend.MachineConfig, hostname string, targetBuckets map[string]string) error {
	checked := make(map[string]bool)
	for _, bucketID := range targetBuckets {
		if bucketID == "" || checked[bucketID] {
			continue
		}
		checked[bucketID] = true
		if _, err := ensureBucketInteractive(store, cfgPath, cfg, hostname, bucketID, os.Stdin, os.Stdout); err != nil {
			return err
		}
	}
	return nil
}

func ensureBucketInteractive(store *cache.Store, cfgPath string, cfg *backend.MachineConfig, hostname, bucketID string, in io.Reader, out io.Writer) (cache.Bucket, error) {
	b, err := store.GetBucket(bucketID)
	if err == nil {
		return b, nil
	}
	if !errors.Is(err, cache.ErrNotFound) {
		return cache.Bucket{}, err
	}

	fmt.Fprintf(out, "Bucket %q does not exist. Create it? [Y/n] ", bucketID)
	reader := bufio.NewReader(in)
	line, _ := reader.ReadString('\n')
	answer := strings.ToLower(strings.TrimSpace(line))
	if answer != "" && answer != "y" && answer != "yes" {
		return cache.Bucket{}, fmt.Errorf("aborted creating bucket %q", bucketID)
	}

	clock, err := store.NextClock()
	if err != nil {
		return cache.Bucket{}, err
	}
	b = cache.Bucket{
		ID:       bucketID,
		Name:     bucketID,
		Machines: []string{hostname},
		Clock:    clock,
		Author:   hostname,
	}
	if err := store.SaveBucket(b); err != nil {
		return cache.Bucket{}, err
	}
	if !slices.Contains(cfg.Buckets, bucketID) {
		cfg.Buckets = append(cfg.Buckets, bucketID)
		if err := backend.SaveMachineConfig(cfgPath, *cfg); err != nil {
			return cache.Bucket{}, err
		}
	}
	return b, nil
}

func printBucketTree(store *cache.Store, activeBucketID string, out io.Writer) error {
	buckets, err := store.ListBuckets()
	if err != nil {
		return err
	}
	if len(buckets) == 0 {
		fmt.Fprintln(out, "(no buckets)")
		return nil
	}

	byID := make(map[string]cache.Bucket, len(buckets))
	hasParent := make(map[string]bool)
	for _, b := range buckets {
		byID[b.ID] = b
		for _, child := range b.Includes {
			hasParent[child] = true
		}
	}

	var roots []string
	for _, b := range buckets {
		if !hasParent[b.ID] {
			roots = append(roots, b.ID)
		}
	}
	if len(roots) == 0 {
		for _, b := range buckets {
			roots = append(roots, b.ID)
		}
	}
	slices.Sort(roots)

	var render func(id string, depth int, path map[string]bool)
	render = func(id string, depth int, path map[string]bool) {
		b, ok := byID[id]
		if !ok {
			return
		}
		indent := strings.Repeat("  ", depth)
		marker := "  "
		suffix := ""
		if b.ID == activeBucketID {
			marker = "* "
			suffix = " [active]"
		}

		scope := strings.Join(b.Machines, ", ")
		if slices.Contains(b.Machines, cache.GlobalMachineWildcard) {
			scope = "global"
		}
		if scope == "" {
			scope = "unassigned"
		}

		fmt.Fprintf(out, "%s%s%s (%s)%s\n", indent, marker, b.ID, scope, suffix)

		intents, _ := store.ListPackageIntentsByBucket(b.ID)
		var pkgs []string
		for _, intent := range intents {
			if intent.State == cache.IntentStateInstalled {
				pkgs = append(pkgs, intent.ArchName)
			}
		}
		slices.Sort(pkgs)
		if len(pkgs) > 0 {
			fmt.Fprintf(out, "%s    packages: %s\n", indent, strings.Join(pkgs, ", "))
		}

		if path[id] {
			return
		}
		nextPath := make(map[string]bool, len(path)+1)
		for k, v := range path {
			nextPath[k] = v
		}
		nextPath[id] = true

		children := slices.Clone(b.Includes)
		slices.Sort(children)
		for _, child := range children {
			render(child, depth+1, nextPath)
		}
	}

	for _, root := range roots {
		render(root, 0, map[string]bool{})
	}
	return nil
}

func runUpdateSync(store *cache.Store, repoClient *repology.Client, stateManager *state.Manager, cfg backend.MachineConfig, hostname string) {
	if _, err := backend.AdoptAll(store, hostname, cfg.Backends); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: adoption scan failed: %v\n", err)
	}
	_, _ = stateManager.BuildSnapshot()

	if len(cfg.Peers) == 0 {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	peerErrs := stateManager.SyncWithPeers(ctx, cfg.Peers)
	for peer, err := range peerErrs {
		fmt.Fprintf(os.Stderr, "Warning: peer sync %s failed: %v\n", peer, err)
	}

	plan, err := stateManager.ComputePlan()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: reconciliation plan failed: %v\n", err)
		return
	}

	changed := false
	for _, pkg := range plan.InstallExplicit {
		if installSyncedPackage(store, repoClient, cfg.Backends, pkg, true, false) {
			changed = true
		}
	}
	for _, pkg := range plan.InstallParity {
		if installSyncedPackage(store, repoClient, cfg.Backends, pkg, false, true) {
			changed = true
		}
	}
	for _, pkg := range plan.Remove {
		if removeSyncedPackage(store, pkg) {
			changed = true
		}
	}

	if changed {
		_, _ = stateManager.BuildSnapshot()
	}
}

func installSyncedPackage(store *cache.Store, repoClient *repology.Client, priority []string, archName string, isExplicit, isParity bool) bool {
	bName, err := backend.ResolveBackend("", archName, priority, nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: %v\n", err)
		return false
	}
	runner, err := backend.Get(bName)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: %v\n", err)
		return false
	}

	targets := []string{archName}
	if bName == "lix" {
		translated, err := translateTargets(store, repoClient, targets)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Warning: skipping %s: %v\n", archName, err)
			return false
		}
		targets = translated
	}

	beforeBins, _ := state.GetEnvironmentBinaries(bName)
	execCmd := &cli.ParsedCommand{
		Backend:   bName,
		Operation: cli.OpSync,
		Targets:   targets,
	}
	if err := runner.Execute(execCmd); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: failed to install synced package %s: %v\n", archName, err)
		return false
	}

	afterBins, _ := state.GetEnvironmentBinaries(bName)
	_ = store.MarkInstalled(archName, bName, isExplicit, isParity)
	for _, bin := range state.CalculateBinaryDiff(beforeBins, afterBins) {
		_ = store.AddBinary(bin, archName, bName)
	}
	return true
}

func removeSyncedPackage(store *cache.Store, archName string) bool {
	localPkgs, err := store.ListLocalPackages()
	if err != nil {
		return false
	}
	removed := false
	for _, lp := range localPkgs {
		if lp.ArchName != archName {
			continue
		}
		runner, err := backend.Get(lp.Backend)
		if err != nil {
			continue
		}
		target := archName
		if lp.Backend == "lix" {
			if trans, _, err := store.GetTranslation(archName, "nix_unstable"); err == nil && trans != "" {
				target = trans
			}
		}
		execCmd := &cli.ParsedCommand{
			Backend:   lp.Backend,
			Operation: cli.OpRemove,
			Targets:   []string{target},
		}
		if err := runner.Execute(execCmd); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: failed to remove %s on %s: %v\n", archName, lp.Backend, err)
			continue
		}
		_ = store.RemovePackage(archName, lp.Backend)
		removed = true
	}
	return removed
}
