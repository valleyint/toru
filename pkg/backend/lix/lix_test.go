package lix

import (
	"io/fs"
	"os"
	"reflect"
	"testing"

	"toru/pkg/backend"
	"toru/pkg/cli"
)

func TestLixRunner(t *testing.T) {
	tests := []struct {
		name         string
		cmd          *cli.ParsedCommand
		expectedCmds [][]string
		wantErr      bool
	}{
		{
			name: "Install packages",
			cmd: &cli.ParsedCommand{
				Operation: cli.OpSync,
				Targets:   []string{"python", "go"},
			},
			expectedCmds: [][]string{
				{"nix", "profile", "install", "nixpkgs#python", "nixpkgs#go"},
			},
			wantErr: false,
		},
		{
			name: "System upgrade",
			cmd: &cli.ParsedCommand{
				Operation: cli.OpSync,
				Modifiers: cli.Modifiers{SysUpgrade: true},
			},
			expectedCmds: [][]string{
				{"nix", "profile", "upgrade", ".*"},
			},
			wantErr: false,
		},
		{
			name: "Clean cache",
			cmd: &cli.ParsedCommand{
				Operation: cli.OpSync,
				Modifiers: cli.Modifiers{Clean: 1},
			},
			expectedCmds: [][]string{
				{"nix", "store", "gc"},
			},
			wantErr: false,
		},
		{
			name: "Remove package",
			cmd: &cli.ParsedCommand{
				Operation: cli.OpRemove,
				Targets:   []string{"neovim"},
			},
			expectedCmds: [][]string{
				{"nix", "profile", "remove", "neovim"},
			},
			wantErr: false,
		},
		{
			name: "Query updates (dry run)",
			cmd: &cli.ParsedCommand{
				Operation: cli.OpQuery,
				Modifiers: cli.Modifiers{SysUpgrade: true},
			},
			expectedCmds: [][]string{
				{"nix", "profile", "upgrade", ".*", "--dry-run"},
			},
			wantErr: false,
		},
		{
			name: "Sync databases no-op",
			cmd: &cli.ParsedCommand{
				Operation: cli.OpSync,
				Modifiers: cli.Modifiers{Refresh: 1},
				Targets:   []string{},
			},
			expectedCmds: nil, // no command executed
			wantErr:      false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runner := New()
			var gotCmds [][]string

			// Mock the execution
			runner.ExecFunc = func(name string, args ...string) error {
				fullCmd := append([]string{name}, args...)
				gotCmds = append(gotCmds, fullCmd)
				return nil
			}

			err := runner.Execute(tt.cmd)
			if (err != nil) != tt.wantErr {
				t.Errorf("Execute() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			
			if len(gotCmds) == 0 && len(tt.expectedCmds) == 0 {
				return // both are empty/nil
			}

			if !reflect.DeepEqual(gotCmds, tt.expectedCmds) {
				t.Errorf("Execute() got = %v, want %v", gotCmds, tt.expectedCmds)
			}
		})
	}
}

type fakeDirEntry struct {
	name string
	dir  bool
}

func (f fakeDirEntry) Name() string               { return f.name }
func (f fakeDirEntry) IsDir() bool                { return f.dir }
func (f fakeDirEntry) Type() fs.FileMode          { return 0 }
func (f fakeDirEntry) Info() (fs.FileInfo, error) { return nil, nil }

func TestLixRunner_Inventory(t *testing.T) {
	r := New()
	r.OutputFunc = func(name string, args ...string) ([]byte, error) {
		return []byte(`{
			"elements": {
				"neovim": {"storePaths": ["/nix/store/abc-neovim"]},
				"ripgrep": {"storePaths": ["/nix/store/def-ripgrep"]}
			}
		}`), nil
	}
	r.ReadDirFunc = func(path string) ([]os.DirEntry, error) {
		switch path {
		case "/nix/store/abc-neovim/bin":
			return []os.DirEntry{fakeDirEntry{name: "nvim"}, fakeDirEntry{name: "subdir", dir: true}}, nil
		case "/nix/store/def-ripgrep/bin":
			return []os.DirEntry{fakeDirEntry{name: "rg"}}, nil
		default:
			return nil, os.ErrNotExist
		}
	}

	got, err := r.Inventory()
	if err != nil {
		t.Fatalf("Inventory() error = %v", err)
	}
	want := []backend.AdoptedPackage{
		{ArchName: "neovim", Backend: "lix", IsExplicit: true, Binaries: []string{"nvim"}},
		{ArchName: "ripgrep", Backend: "lix", IsExplicit: true, Binaries: []string{"rg"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Inventory() = %+v, want %+v", got, want)
	}
}
