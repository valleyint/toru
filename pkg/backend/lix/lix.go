// Package lix implements the Lix/Flakes backend runner using nix profile.
package lix

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"

	"toru/pkg/backend"
	"toru/pkg/cli"
)

// LixRunner implements backend.Runner for Lix using modern Flake profile commands.
type LixRunner struct {
	ExecFunc    func(name string, args ...string) error
	OutputFunc  func(name string, args ...string) ([]byte, error)
	ReadDirFunc func(name string) ([]os.DirEntry, error)
}

// New returns a LixRunner wired to real OS command and filesystem calls.
func New() *LixRunner {
	l := &LixRunner{}
	l.ExecFunc = l.defaultRunCommand
	l.OutputFunc = l.defaultOutputCommand
	l.ReadDirFunc = os.ReadDir
	return l
}

// Name returns the backend identifier ("lix").
func (l *LixRunner) Name() string {
	return "lix"
}

func (l *LixRunner) defaultRunCommand(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin

	if err := cmd.Run(); err != nil {
		return fmt.Errorf("failed to run %s %v: %w", name, args, err)
	}
	return nil
}

func (l *LixRunner) defaultOutputCommand(name string, args ...string) ([]byte, error) {
	out, err := exec.Command(name, args...).Output()
	if err != nil {
		return nil, fmt.Errorf("failed to run %s %v: %w", name, args, err)
	}
	return out, nil
}

func (l *LixRunner) runCommand(name string, args ...string) error {
	return l.ExecFunc(name, args...)
}

// Execute translates cmd into Lix/Flake profile commands and runs them.
func (l *LixRunner) Execute(cmd *cli.ParsedCommand) error {
	if cmd.Modifiers.Help {
		return l.runCommand("nix", "profile", "--help")
	}

	switch cmd.Operation {
	case cli.OpSync:
		return l.executeSync(cmd)
	case cli.OpRemove:
		return l.executeRemove(cmd)
	case cli.OpQuery:
		return l.executeQuery(cmd)
	case cli.OpDatabase:
		return l.executeDatabase(cmd)
	case cli.OpFiles:
		return l.executeFiles(cmd)
	case cli.OpDeptest:
		return l.executeDeptest(cmd)
	case cli.OpUpgrade:
		return l.executeUpgrade(cmd)
	default:
		return fmt.Errorf("unsupported lix operation: %v", cmd.Operation)
	}
}

type profileListJSON struct {
	Elements map[string]struct {
		StorePaths []string `json:"storePaths"`
	} `json:"elements"`
}

// Inventory inspects packages installed in the active nix profile and scans
// their store output bin directories for exposed executables.
func (l *LixRunner) Inventory() ([]backend.AdoptedPackage, error) {
	raw, err := l.OutputFunc("nix", "profile", "list", "--json")
	if err != nil {
		return nil, err
	}

	var parsed profileListJSON
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("parse nix profile list json: %w", err)
	}

	names := make([]string, 0, len(parsed.Elements))
	for name := range parsed.Elements {
		names = append(names, name)
	}
	slices.Sort(names)

	pkgs := make([]backend.AdoptedPackage, 0, len(names))
	for _, name := range names {
		elem := parsed.Elements[name]
		binSet := make(map[string]struct{})
		for _, sp := range elem.StorePaths {
			entries, err := l.ReadDirFunc(filepath.Join(sp, "bin"))
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("read store bin dir for %s: %w", name, err)
			}
			for _, e := range entries {
				if !e.IsDir() {
					binSet[e.Name()] = struct{}{}
				}
			}
		}

		bins := make([]string, 0, len(binSet))
		for b := range binSet {
			bins = append(bins, b)
		}
		slices.Sort(bins)

		pkgs = append(pkgs, backend.AdoptedPackage{
			ArchName:   name,
			Backend:    l.Name(),
			IsExplicit: true,
			Binaries:   bins,
		})
	}

	return pkgs, nil
}

func (l *LixRunner) executeSync(cmd *cli.ParsedCommand) error {
	if cmd.Modifiers.Refresh > 0 && !cmd.Modifiers.SysUpgrade && len(cmd.Targets) == 0 {
		fmt.Println("Lix backend: Registry is always live. Databases are up to date.")
		return nil
	}

	if cmd.Modifiers.SysUpgrade {
		fmt.Println("Lix backend: Upgrading profile...")
		if err := l.runCommand("nix", "profile", "upgrade", ".*"); err != nil {
			return err
		}
	}

	if cmd.Modifiers.Clean > 0 {
		fmt.Println("Lix backend: Collecting garbage...")
		if err := l.runCommand("nix", "store", "gc"); err != nil {
			return err
		}
	}

	if cmd.Modifiers.Search && len(cmd.Targets) > 0 {
		args := append([]string{"search", "nixpkgs"}, cmd.Targets...)
		return l.runCommand("nix", args...)
	}

	if len(cmd.Targets) > 0 && !cmd.Modifiers.Search {
		args := []string{"profile", "install"}
		for _, pkg := range cmd.Targets {
			args = append(args, fmt.Sprintf("nixpkgs#%s", pkg))
		}
		return l.runCommand("nix", args...)
	}

	return nil
}

func (l *LixRunner) executeRemove(cmd *cli.ParsedCommand) error {
	if len(cmd.Targets) == 0 {
		return fmt.Errorf("no targets specified for removal")
	}
	args := append([]string{"profile", "remove"}, cmd.Targets...)
	return l.runCommand("nix", args...)
}

func (l *LixRunner) executeQuery(cmd *cli.ParsedCommand) error {
	if cmd.Modifiers.SysUpgrade {
		fmt.Println("Lix backend: Checking for updates (dry-run)...")
		return l.runCommand("nix", "profile", "upgrade", ".*", "--dry-run")
	}
	return l.runCommand("nix", "profile", "list")
}

func (l *LixRunner) executeDatabase(cmd *cli.ParsedCommand) error {
	fmt.Println("Warning: Flakes do not natively support pacman database manipulation outside of declarative config.")
	return nil
}

func (l *LixRunner) executeFiles(cmd *cli.ParsedCommand) error {
	if len(cmd.Targets) > 0 {
		args := append([]string{"locate"}, cmd.Targets...)
		return l.runCommand("nix", args...)
	}
	return nil
}

func (l *LixRunner) executeDeptest(cmd *cli.ParsedCommand) error {
	fmt.Println("Lix backend: Dependencies are structurally guaranteed.")
	return nil
}

func (l *LixRunner) executeUpgrade(cmd *cli.ParsedCommand) error {
	if len(cmd.Targets) == 0 {
		return fmt.Errorf("no targets specified for local upgrade")
	}
	args := append([]string{"profile", "install"}, cmd.Targets...)
	return l.runCommand("nix", args...)
}
