package cli

import (
	"reflect"
	"testing"
)

func TestParse(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    *ParsedCommand
		wantErr bool
	}{
		{
			name: "Sync single package",
			args: []string{"-S", "python"},
			want: &ParsedCommand{
				Backend:       "lix",
				Operation:     OpSync,
				Modifiers:     Modifiers{},
				Targets:       []string{"python"},
				TargetBuckets: map[string]string{},
			},
		},
		{
			name: "Sync and sysupgrade",
			args: []string{"-Syu"},
			want: &ParsedCommand{
				Backend:       "lix",
				Operation:     OpSync,
				Modifiers:     Modifiers{Refresh: 1, SysUpgrade: true},
				Targets:       []string{},
				TargetBuckets: map[string]string{},
			},
		},
		{
			name: "Sync with double refresh and yay backend",
			args: []string{"--backend=yay", "-Syyu"},
			want: &ParsedCommand{
				Backend:         "yay",
				BackendExplicit: true,
				Operation:       OpSync,
				Modifiers:       Modifiers{Refresh: 2, SysUpgrade: true},
				Targets:         []string{},
				TargetBuckets:   map[string]string{},
			},
		},
		{
			name: "Remove recursive and unneeded",
			args: []string{"-Rns", "neovim"},
			want: &ParsedCommand{
				Backend:       "lix",
				Operation:     OpRemove,
				Modifiers:     Modifiers{Unneeded: true, Recursive: true},
				Targets:       []string{"neovim"},
				TargetBuckets: map[string]string{},
			},
		},
		{
			name: "Remove cascade",
			args: []string{"-Rc", "bash"},
			want: &ParsedCommand{
				Backend:       "lix",
				Operation:     OpRemove,
				Modifiers:     Modifiers{Cascade: true},
				Targets:       []string{"bash"},
				TargetBuckets: map[string]string{},
			},
		},
		{
			name: "Query search",
			args: []string{"-Qs", "python"},
			want: &ParsedCommand{
				Backend:       "lix",
				Operation:     OpQuery,
				Modifiers:     Modifiers{Search: true},
				Targets:       []string{"python"},
				TargetBuckets: map[string]string{},
			},
		},
		{
			name: "Sync clean cache twice",
			args: []string{"-Scc"},
			want: &ParsedCommand{
				Backend:       "lix",
				Operation:     OpSync,
				Modifiers:     Modifiers{Clean: 2},
				Targets:       []string{},
				TargetBuckets: map[string]string{},
			},
		},
		{
			name: "Long flags sync refresh",
			args: []string{"--sync", "--refresh"},
			want: &ParsedCommand{
				Backend:       "lix",
				Operation:     OpSync,
				Modifiers:     Modifiers{Refresh: 1},
				Targets:       []string{},
				TargetBuckets: map[string]string{},
			},
		},
		{
			name: "Help flag standalone",
			args: []string{"--help"},
			want: &ParsedCommand{
				Backend:       "lix",
				Operation:     OpUnknown,
				Modifiers:     Modifiers{Help: true},
				Targets:       []string{},
				TargetBuckets: map[string]string{},
			},
		},
		{
			name: "Help flag with operation",
			args: []string{"-Sh"},
			want: &ParsedCommand{
				Backend:       "lix",
				Operation:     OpSync,
				Modifiers:     Modifiers{Help: true},
				Targets:       []string{},
				TargetBuckets: map[string]string{},
			},
		},
		{
			name: "Sync grouped package:bucket targets",
			args: []string{"-S", "git", "htop", "neovim:dev", "ripgrep:cli", "curl"},
			want: &ParsedCommand{
				Backend:   "lix",
				Operation: OpSync,
				Targets:   []string{"git", "htop", "neovim", "ripgrep", "curl"},
				TargetBuckets: map[string]string{
					"git":     "dev",
					"htop":    "dev",
					"neovim":  "dev",
					"ripgrep": "cli",
				},
			},
		},
		{
			name: "Sync standalone :bucket target",
			args: []string{"-S", "git", "htop", ":dev"},
			want: &ParsedCommand{
				Backend:   "lix",
				Operation: OpSync,
				Targets:   []string{"git", "htop"},
				TargetBuckets: map[string]string{
					"git":  "dev",
					"htop": "dev",
				},
			},
		},
		{
			name: "Database move package into origin-scoped bucket",
			args: []string{"-D", "neovim:arch:default"},
			want: &ParsedCommand{
				Backend:       "lix",
				Operation:     OpDatabase,
				Targets:       []string{"neovim"},
				TargetBuckets: map[string]string{"neovim": "arch:default"},
			},
		},
		{
			name: "Bucket print tree",
			args: []string{"-B"},
			want: &ParsedCommand{
				Backend:       "lix",
				Operation:     OpBucket,
				Targets:       []string{},
				TargetBuckets: map[string]string{},
			},
		},
		{
			name: "Bucket set active",
			args: []string{"-B", "dev"},
			want: &ParsedCommand{
				Backend:       "lix",
				Operation:     OpBucket,
				Targets:       []string{"dev"},
				TargetBuckets: map[string]string{},
			},
		},
		{
			name: "Bucket add machine",
			args: []string{"-Ba", "dev", "nix-laptop"},
			want: &ParsedCommand{
				Backend:       "lix",
				Operation:     OpBucket,
				Modifiers:     Modifiers{BucketAdd: true},
				Targets:       []string{"dev", "nix-laptop"},
				TargetBuckets: map[string]string{},
			},
		},
		{
			name: "Bucket remove current machine",
			args: []string{"-Br", "dev"},
			want: &ParsedCommand{
				Backend:       "lix",
				Operation:     OpBucket,
				Modifiers:     Modifiers{BucketRemove: true},
				Targets:       []string{"dev"},
				TargetBuckets: map[string]string{},
			},
		},
		{
			name: "Bucket include child in parent",
			args: []string{"-Bi", "arch:rust::dev"},
			want: &ParsedCommand{
				Backend:       "lix",
				Operation:     OpBucket,
				Modifiers:     Modifiers{BucketInclude: true},
				Targets:       []string{},
				TargetBuckets: map[string]string{},
				IncludeChild:  "arch:rust",
				IncludeParent: "dev",
			},
		},
		{
			name:    "Missing operation",
			args:    []string{"python"},
			wantErr: true,
		},
		{
			name:    "Operation flag not first",
			args:    []string{"-yS"},
			wantErr: true,
		},
		{
			name:    "Unsupported short flag",
			args:    []string{"-Sz"},
			wantErr: true,
		},
		{
			name:    "Unsupported long flag",
			args:    []string{"--sync", "--invalidflag"},
			wantErr: true,
		},
		{
			name:    "Unsupported backend",
			args:    []string{"--backend=apt", "-S", "python"},
			wantErr: true,
		},
		{
			name:    "Bucket add outside -B",
			args:    []string{"-Sa", "neovim"},
			wantErr: true,
		},
		{
			name:    "Mutually exclusive -Ba and -Br",
			args:    []string{"-Bar", "dev"},
			wantErr: true,
		},
		{
			name:    "Invalid -Bi format",
			args:    []string{"-Bi", "child:parent"},
			wantErr: true,
		},
		{
			name:    "Empty bucket name in package:bucket",
			args:    []string{"-S", "neovim:"},
			wantErr: true,
		},
		{
			name:    "Standalone :bucket with no preceding packages",
			args:    []string{"-S", ":dev"},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Parse(tt.args)
			if (err != nil) != tt.wantErr {
				t.Errorf("Parse() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Parse() = %+v, want %+v", got, tt.want)
			}
		})
	}
}
