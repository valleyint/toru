// Package yay implements the Arch Linux and AUR backend runner using yay and pacman.
package yay

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"toru/pkg/backend"
	"toru/pkg/cli"
)

// YayRunner implements backend.Runner for Arch Linux via yay and pacman.
type YayRunner struct {
	ExecFunc   func(args ...string) error
	OutputFunc func(name string, args ...string) ([]byte, error)
}

// New returns a YayRunner wired to real OS commands.
func New() *YayRunner {
	y := &YayRunner{}
	y.ExecFunc = y.defaultRunCommand
	y.OutputFunc = y.defaultOutputCommand
	return y
}

// Name returns the backend identifier ("yay").
func (y *YayRunner) Name() string {
	return "yay"
}

// Execute reconstructs native yay/pacman flags from cmd and runs yay.
func (y *YayRunner) Execute(cmd *cli.ParsedCommand) error {
	var args []string

	switch cmd.Operation {
	case cli.OpSync:
		args = append(args, "-S")
	case cli.OpRemove:
		args = append(args, "-R")
	case cli.OpQuery:
		args = append(args, "-Q")
	case cli.OpDatabase:
		args = append(args, "-D")
	case cli.OpUpgrade:
		args = append(args, "-U")
	case cli.OpFiles:
		args = append(args, "-F")
	case cli.OpDeptest:
		args = append(args, "-T")
	default:
		return fmt.Errorf("unknown operation: %s", cmd.Operation)
	}

	modifiers := ""
	for i := 0; i < cmd.Modifiers.Refresh; i++ {
		modifiers += "y"
	}
	if cmd.Modifiers.SysUpgrade {
		modifiers += "u"
	}
	for i := 0; i < cmd.Modifiers.Clean; i++ {
		modifiers += "c"
	}
	if cmd.Modifiers.Search {
		modifiers += "s"
	}
	if cmd.Modifiers.Info {
		modifiers += "i"
	}
	if cmd.Modifiers.Recursive {
		modifiers += "s"
	}
	if cmd.Modifiers.Unneeded {
		modifiers += "n"
	}
	if cmd.Modifiers.Cascade {
		modifiers += "c"
	}
	if cmd.Modifiers.Quiet {
		modifiers += "q"
	}
	if cmd.Modifiers.Help {
		modifiers += "h"
	}

	if modifiers != "" {
		args[0] = args[0] + modifiers
	}

	args = append(args, cmd.Targets...)
	return y.runCommand(args...)
}

// Inventory inspects installed pacman packages, their install reasons, reverse
// dependency parents, and owned /usr/bin executables.
func (y *YayRunner) Inventory() ([]backend.AdoptedPackage, error) {
	qiRaw, err := y.OutputFunc("pacman", "-Qi")
	if err != nil {
		return nil, err
	}
	qlRaw, err := y.OutputFunc("pacman", "-Ql")
	if err != nil {
		return nil, err
	}

	binsByPkg := parsePacmanFileList(qlRaw)
	pkgs := parsePacmanInfo(qiRaw, y.Name(), binsByPkg)
	return pkgs, nil
}

func parsePacmanFileList(raw []byte) map[string][]string {
	byPkg := make(map[string]map[string]struct{})
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 {
			continue
		}
		pkg, filePath := fields[0], fields[1]
		if !strings.HasPrefix(filePath, "/usr/bin/") || strings.HasSuffix(filePath, "/") {
			continue
		}
		rel := strings.TrimPrefix(filePath, "/usr/bin/")
		if strings.Contains(rel, "/") {
			continue
		}
		if byPkg[pkg] == nil {
			byPkg[pkg] = make(map[string]struct{})
		}
		byPkg[pkg][filepath.Base(filePath)] = struct{}{}
	}

	out := make(map[string][]string, len(byPkg))
	for pkg, set := range byPkg {
		bins := make([]string, 0, len(set))
		for b := range set {
			bins = append(bins, b)
		}
		slices.Sort(bins)
		out[pkg] = bins
	}
	return out
}

func parsePacmanInfo(raw []byte, backendName string, binsByPkg map[string][]string) []backend.AdoptedPackage {
	var pkgs []backend.AdoptedPackage
	var cur *backend.AdoptedPackage

	flush := func() {
		if cur == nil || cur.ArchName == "" {
			return
		}
		cur.Binaries = binsByPkg[cur.ArchName]
		slices.Sort(cur.Parents)
		pkgs = append(pkgs, *cur)
		cur = nil
	}

	scanner := bufio.NewScanner(bytes.NewReader(raw))
	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) == "" {
			flush()
			continue
		}
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)

		if cur == nil {
			cur = &backend.AdoptedPackage{Backend: backendName}
		}

		switch key {
		case "Name":
			cur.ArchName = val
		case "Install Reason":
			cur.IsExplicit = strings.HasPrefix(val, "Explicitly")
		case "Required By":
			if val != "" && val != "None" {
				cur.Parents = append(cur.Parents, strings.Fields(val)...)
			}
		}
	}
	flush()

	slices.SortFunc(pkgs, func(a, b backend.AdoptedPackage) int {
		return strings.Compare(a.ArchName, b.ArchName)
	})
	return pkgs
}

func (y *YayRunner) defaultRunCommand(args ...string) error {
	cmd := exec.Command("yay", args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin

	if err := cmd.Run(); err != nil {
		return fmt.Errorf("failed to run yay %v: %w", args, err)
	}
	return nil
}

func (y *YayRunner) defaultOutputCommand(name string, args ...string) ([]byte, error) {
	out, err := exec.Command(name, args...).Output()
	if err != nil {
		return nil, fmt.Errorf("failed to run %s %v: %w", name, args, err)
	}
	return out, nil
}

func (y *YayRunner) runCommand(args ...string) error {
	return y.ExecFunc(args...)
}
