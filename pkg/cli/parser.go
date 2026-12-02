// Package cli parses Pacman-compatible command-line flags and Toru bucket
// operations into a structured ParsedCommand.
package cli

import (
	"fmt"
	"strings"
)

// OperationType identifies the primary mode of a Toru invocation.
type OperationType string

const (
	// OpSync corresponds to -S / --sync.
	OpSync OperationType = "SYNC"
	// OpRemove corresponds to -R / --remove.
	OpRemove OperationType = "REMOVE"
	// OpQuery corresponds to -Q / --query.
	OpQuery OperationType = "QUERY"
	// OpDatabase corresponds to -D / --database.
	OpDatabase OperationType = "DATABASE"
	// OpUpgrade corresponds to -U / --upgrade.
	OpUpgrade OperationType = "UPGRADE"
	// OpFiles corresponds to -F / --files.
	OpFiles OperationType = "FILES"
	// OpDeptest corresponds to -T / --deptest.
	OpDeptest OperationType = "DEPTEST"
	// OpBucket corresponds to -B bucket operations.
	OpBucket OperationType = "BUCKET"
	// OpUnknown indicates no primary operation was provided.
	OpUnknown OperationType = "UNKNOWN"
)

// Modifiers holds optional flags that refine a primary operation.
type Modifiers struct {
	Refresh       int  // -y, --refresh (repeatable)
	SysUpgrade    bool // -u, --sysupgrade
	Clean         int  // -c, --clean in -S context (repeatable)
	Search        bool // -s, --search in -S/-Q context
	Info          bool // -i, --info
	Recursive     bool // -s, --recursive in -R context
	Unneeded      bool // -n, --unneeded in -R context
	Cascade       bool // -c, --cascade in -R context
	Quiet         bool // -q, --quiet
	List          bool // -l, --list
	Download      bool // -w, --downloadonly
	Groups        bool // -g, --groups
	Print         bool // -p, --print
	Help          bool // -h, --help
	BucketAdd     bool // -Ba add machine to bucket
	BucketRemove  bool // -Br remove machine from bucket
	BucketInclude bool // -Bi include child bucket in parent bucket
}

// ParsedCommand holds the structured intent parsed from CLI arguments.
type ParsedCommand struct {
	Backend         string
	BackendExplicit bool
	Operation       OperationType
	Modifiers       Modifiers
	Targets         []string
	TargetBuckets   map[string]string
	IncludeChild    string
	IncludeParent   string
}

// Parse analyzes raw CLI arguments (excluding argv[0]) and returns a validated
// ParsedCommand.
func Parse(args []string) (*ParsedCommand, error) {
	cmd := &ParsedCommand{
		Backend:       "lix",
		Operation:     OpUnknown,
		Modifiers:     Modifiers{},
		Targets:       []string{},
		TargetBuckets: map[string]string{},
	}

	var rawTargets []string

	for _, arg := range args {
		if strings.HasPrefix(arg, "--backend=") {
			cmd.Backend = strings.TrimPrefix(arg, "--backend=")
			cmd.BackendExplicit = true
			continue
		}

		if strings.HasPrefix(arg, "--") {
			switch arg {
			case "--sync":
				cmd.Operation = OpSync
			case "--remove":
				cmd.Operation = OpRemove
			case "--query":
				cmd.Operation = OpQuery
			case "--database":
				cmd.Operation = OpDatabase
			case "--upgrade":
				cmd.Operation = OpUpgrade
			case "--files":
				cmd.Operation = OpFiles
			case "--deptest":
				cmd.Operation = OpDeptest
			case "--refresh":
				cmd.Modifiers.Refresh++
			case "--sysupgrade":
				cmd.Modifiers.SysUpgrade = true
			case "--clean":
				cmd.Modifiers.Clean++
			case "--search":
				cmd.Modifiers.Search = true
			case "--info":
				cmd.Modifiers.Info = true
			case "--recursive":
				cmd.Modifiers.Recursive = true
			case "--unneeded":
				cmd.Modifiers.Unneeded = true
			case "--cascade":
				cmd.Modifiers.Cascade = true
			case "--quiet":
				cmd.Modifiers.Quiet = true
			case "--list":
				cmd.Modifiers.List = true
			case "--downloadonly":
				cmd.Modifiers.Download = true
			case "--groups":
				cmd.Modifiers.Groups = true
			case "--print":
				cmd.Modifiers.Print = true
			case "--help":
				cmd.Modifiers.Help = true
			default:
				return nil, fmt.Errorf("unsupported long flag: %s", arg)
			}
			continue
		}

		if strings.HasPrefix(arg, "-") && len(arg) > 1 {
			for i, char := range arg[1:] {
				switch char {
				case 'S':
					if i != 0 {
						return nil, fmt.Errorf("operation flags like 'S' must be the first flag in a group")
					}
					cmd.Operation = OpSync
				case 'R':
					if i != 0 {
						return nil, fmt.Errorf("operation flags like 'R' must be the first flag in a group")
					}
					cmd.Operation = OpRemove
				case 'Q':
					if i != 0 {
						return nil, fmt.Errorf("operation flags like 'Q' must be the first flag in a group")
					}
					cmd.Operation = OpQuery
				case 'D':
					if i != 0 {
						return nil, fmt.Errorf("operation flags like 'D' must be the first flag in a group")
					}
					cmd.Operation = OpDatabase
				case 'U':
					if i != 0 {
						return nil, fmt.Errorf("operation flags like 'U' must be the first flag in a group")
					}
					cmd.Operation = OpUpgrade
				case 'F':
					if i != 0 {
						return nil, fmt.Errorf("operation flags like 'F' must be the first flag in a group")
					}
					cmd.Operation = OpFiles
				case 'T':
					if i != 0 {
						return nil, fmt.Errorf("operation flags like 'T' must be the first flag in a group")
					}
					cmd.Operation = OpDeptest
				case 'B':
					if i != 0 {
						return nil, fmt.Errorf("operation flags like 'B' must be the first flag in a group")
					}
					cmd.Operation = OpBucket
				case 'y':
					cmd.Modifiers.Refresh++
				case 'u':
					cmd.Modifiers.SysUpgrade = true
				case 'c':
					cmd.Modifiers.Clean++
				case 's':
					cmd.Modifiers.Search = true
				case 'n':
					cmd.Modifiers.Unneeded = true
				case 'i':
					cmd.Modifiers.Info = true
				case 'q':
					cmd.Modifiers.Quiet = true
				case 'l':
					cmd.Modifiers.List = true
				case 'w':
					cmd.Modifiers.Download = true
				case 'g':
					cmd.Modifiers.Groups = true
				case 'p':
					cmd.Modifiers.Print = true
				case 'h':
					cmd.Modifiers.Help = true
				case 'a':
					cmd.Modifiers.BucketAdd = true
				case 'r':
					cmd.Modifiers.BucketRemove = true
				default:
					return nil, fmt.Errorf("unsupported short flag: -%c in %s", char, arg)
				}
			}
			continue
		}

		rawTargets = append(rawTargets, arg)
	}

	if cmd.Operation == OpRemove {
		if cmd.Modifiers.Clean > 0 {
			cmd.Modifiers.Cascade = true
			cmd.Modifiers.Clean--
		}
		if cmd.Modifiers.Search {
			cmd.Modifiers.Recursive = true
			cmd.Modifiers.Search = false
		}
	}

	if cmd.Operation == OpBucket {
		if cmd.Modifiers.Info {
			cmd.Modifiers.BucketInclude = true
			cmd.Modifiers.Info = false
		}
		if err := validateBucketCommand(cmd, rawTargets); err != nil {
			return nil, err
		}
	} else {
		if cmd.Modifiers.BucketAdd || cmd.Modifiers.BucketRemove {
			return nil, fmt.Errorf("flags -a and -r are only valid with -B")
		}
		if err := parseTargets(cmd, rawTargets); err != nil {
			return nil, err
		}
	}

	if cmd.Operation == OpUnknown && !cmd.Modifiers.Help {
		return nil, fmt.Errorf("no primary operation specified (e.g., -S, -R, -Q, -B)")
	}

	if cmd.Backend != "yay" && cmd.Backend != "lix" {
		return nil, fmt.Errorf("unsupported backend: %s (must be 'lix' or 'yay')", cmd.Backend)
	}

	return cmd, nil
}

func validateBucketCommand(cmd *ParsedCommand, rawTargets []string) error {
	modeCount := 0
	if cmd.Modifiers.BucketAdd {
		modeCount++
	}
	if cmd.Modifiers.BucketRemove {
		modeCount++
	}
	if cmd.Modifiers.BucketInclude {
		modeCount++
	}
	if modeCount > 1 {
		return fmt.Errorf("-Ba, -Br, and -Bi are mutually exclusive")
	}

	if cmd.Modifiers.Help {
		cmd.Targets = append(cmd.Targets, rawTargets...)
		return nil
	}

	switch {
	case cmd.Modifiers.BucketInclude:
		if len(rawTargets) != 1 {
			return fmt.Errorf("-Bi requires exactly one argument in <child>::<parent> format")
		}
		child, parent, ok := strings.Cut(rawTargets[0], "::")
		if !ok || child == "" || parent == "" {
			return fmt.Errorf("invalid -Bi target %q: expected <child>::<parent>", rawTargets[0])
		}
		cmd.IncludeChild = child
		cmd.IncludeParent = parent
	case cmd.Modifiers.BucketAdd, cmd.Modifiers.BucketRemove:
		if len(rawTargets) < 1 || len(rawTargets) > 2 {
			return fmt.Errorf("-Ba/-Br require <bucket> and an optional <machine>")
		}
		cmd.Targets = append(cmd.Targets, rawTargets...)
	default:
		if len(rawTargets) > 1 {
			return fmt.Errorf("-B accepts at most one bucket name")
		}
		cmd.Targets = append(cmd.Targets, rawTargets...)
	}
	return nil
}

func parseTargets(cmd *ParsedCommand, rawTargets []string) error {
	if cmd.Operation != OpSync && cmd.Operation != OpRemove && cmd.Operation != OpDatabase {
		cmd.Targets = append(cmd.Targets, rawTargets...)
		return nil
	}

	var pending []string
	for _, raw := range rawTargets {
		pkg, bucket, hasColon := strings.Cut(raw, ":")
		if !hasColon {
			pending = append(pending, raw)
			cmd.Targets = append(cmd.Targets, raw)
			continue
		}
		if bucket == "" {
			return fmt.Errorf("empty bucket name in target %q", raw)
		}
		if pkg != "" {
			pending = append(pending, pkg)
			cmd.Targets = append(cmd.Targets, pkg)
		}
		if len(pending) == 0 {
			return fmt.Errorf("bucket %q has no preceding package targets", bucket)
		}
		for _, p := range pending {
			cmd.TargetBuckets[p] = bucket
		}
		pending = pending[:0]
	}

	return nil
}
