// Package backend defines Toru's package manager runner interface, backend
// registry, per-machine configuration, and pre-existing package adoption.
package backend

import (
	"fmt"
	"slices"

	"toru/pkg/cli"
)

// AdoptedPackage describes a pre-existing package discovered during a local
// backend inventory scan.
type AdoptedPackage struct {
	ArchName   string
	Backend    string
	IsExplicit bool
	Parents    []string
	Binaries   []string
}

// Runner defines the interface implemented by each package manager backend.
type Runner interface {
	// Execute runs the translated native command for cmd.
	Execute(cmd *cli.ParsedCommand) error

	// Inventory inspects packages currently installed on the host for this backend.
	Inventory() ([]AdoptedPackage, error)

	// Name returns the unique identifier of the backend (e.g., "lix", "yay").
	Name() string
}

var registry = make(map[string]Runner)

// Register makes runner available by its Name.
func Register(runner Runner) {
	registry[runner.Name()] = runner
}

// Get returns the registered Runner for name.
func Get(name string) (Runner, error) {
	if runner, exists := registry[name]; exists {
		return runner, nil
	}
	return nil, fmt.Errorf("backend %s not found", name)
}

// RegisteredNames returns the sorted names of all registered backends.
func RegisteredNames() []string {
	names := make([]string, 0, len(registry))
	for name := range registry {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}
