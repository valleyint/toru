// Package cache provides Toru's persistent local document store backed by
// bbolt and BoltHold using JSON serialization.
//
// It manages Repology translations, package buckets, replicated package intents
// with Lamport clocks, local package dependency graphs, PATH binary ownership,
// and peer snapshots.
package cache

import "fmt"

// IntentState represents the desired lifecycle state of a replicated package.
type IntentState string

const (
	// IntentStateInstalled indicates the package should be present on target machines.
	IntentStateInstalled IntentState = "installed"
	// IntentStateRemoved indicates the package should be uninstalled from target machines.
	IntentStateRemoved IntentState = "removed"
)

// GlobalMachineWildcard marks a bucket as targeting all machines in the peer mesh.
const GlobalMachineWildcard = "*"

const localMetaKey = "local"

// Translation caches an Arch package name mapping for a target backend repository.
type Translation struct {
	Key            string `json:"key" boltholdKey:"Key"`
	ArchName       string `json:"arch_name" boltholdIndex:"ArchName"`
	Backend        string `json:"backend" boltholdIndex:"Backend"`
	TranslatedName string `json:"translated_name"`
	MasterName     string `json:"master_name"`
	UpdatedAt      int64  `json:"updated_at"`
}

// Bucket groups packages and implicitly defines their replication scope through
// machine membership. A bucket with a single machine is implicitly local; two
// or more machines make it shared; GlobalMachineWildcard makes it global.
type Bucket struct {
	ID           string   `json:"id" boltholdKey:"ID"`
	Name         string   `json:"name" boltholdIndex:"Name"`
	Machines     []string `json:"machines"`
	Includes     []string `json:"includes"`
	SyncBinaries bool     `json:"sync_binaries"`
	Clock        int64    `json:"clock"`
	Author       string   `json:"author"`
	UpdatedAt    int64    `json:"updated_at"`
}

// PackageIntent records the replicated desired state and single top-level bucket
// ownership for an Arch package name.
type PackageIntent struct {
	ArchName  string      `json:"arch_name" boltholdKey:"ArchName"`
	BucketID  string      `json:"bucket_id" boltholdIndex:"BucketID"`
	State     IntentState `json:"state" boltholdIndex:"State"`
	Clock     int64       `json:"clock"`
	Author    string      `json:"author"`
	UpdatedAt int64       `json:"updated_at"`
}

// LocalPackage tracks a package currently installed on this machine for a
// specific backend, including its dependency parent links.
type LocalPackage struct {
	Key          string   `json:"key" boltholdKey:"Key"`
	ArchName     string   `json:"arch_name" boltholdIndex:"ArchName"`
	Backend      string   `json:"backend" boltholdIndex:"Backend"`
	IsExplicit   bool     `json:"is_explicit" boltholdIndex:"IsExplicit"`
	IsParitySync bool     `json:"is_parity_sync" boltholdIndex:"IsParitySync"`
	Parents      []string `json:"parents"`
	InstalledAt  int64    `json:"installed_at"`
}

// PathBinary maps an executable found in PATH to its providing package and backend.
type PathBinary struct {
	Key        string `json:"key" boltholdKey:"Key"`
	BinaryName string `json:"binary_name" boltholdIndex:"BinaryName"`
	ArchName   string `json:"arch_name" boltholdIndex:"ArchName"`
	Backend    string `json:"backend" boltholdIndex:"Backend"`
}

// InstalledRef summarizes a package installed on a peer machine.
type InstalledRef struct {
	ArchName     string `json:"arch_name"`
	Backend      string `json:"backend"`
	IsExplicit   bool   `json:"is_explicit"`
	IsParitySync bool   `json:"is_parity_sync"`
}

// BinaryRef summarizes a PATH executable exposed by a peer machine.
type BinaryRef struct {
	BinaryName string `json:"binary_name"`
	ArchName   string `json:"arch_name"`
	Backend    string `json:"backend"`
}

// PeerSnapshot captures the latest observed package and binary state for a peer.
type PeerSnapshot struct {
	MachineID      string         `json:"machine_id" boltholdKey:"MachineID"`
	ActiveBackends []string       `json:"active_backends"`
	SnapshotSeq    int64          `json:"snapshot_seq"`
	Installed      []InstalledRef `json:"installed"`
	PathBinaries   []BinaryRef    `json:"path_binaries"`
	UpdatedAt      int64          `json:"updated_at"`
}

// LocalMeta stores machine-local metadata such as the active bucket and clocks.
type LocalMeta struct {
	Key            string `json:"key" boltholdKey:"Key"`
	ActiveBucketID string `json:"active_bucket_id"`
	LamportClock   int64  `json:"lamport_clock"`
	SnapshotSeq    int64  `json:"snapshot_seq"`
}

// DefaultBucketID returns the origin-scoped default bucket ID for machineID.
func DefaultBucketID(machineID string) string {
	return fmt.Sprintf("%s:default", machineID)
}

func translationKey(archName, backend string) string {
	return fmt.Sprintf("%s:%s", archName, backend)
}

func localPackageKey(archName, backend string) string {
	return fmt.Sprintf("%s:%s", archName, backend)
}

func pathBinaryKey(binaryName, archName, backend string) string {
	return fmt.Sprintf("%s:%s:%s", binaryName, archName, backend)
}
