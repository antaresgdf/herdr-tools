package install

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
)

// Release is release.json at the top of a release folder:
//
//	release.json, bin/ (ws, herdr-agents, herdr-bots, herdr-tools, rg; git on macOS),
//	lspd/ (the daemon), git/ (macOS: the git bin/git runs)
type Release struct {
	Version string   `json:"version"`
	OS      string   `json:"os"`
	Arch    string   `json:"arch"`
	API     int      `json:"api"`
	LSP     LSPIndex `json:"lsp"`
}

// LSPIndex names the packages this release can install on demand: the
// language servers, the Node runtime they run on, the diagram renderer.
type LSPIndex struct {
	Node     string             `json:"node"` // the package that holds the Node runtime the daemon runs on
	Packages map[string]Package `json:"packages"`
}

// Package is one archive of the release's source, checked by its SHA-256.
type Package struct {
	ID     string `json:"id"`   // folder name under the LSP folder: name-version
	File   string `json:"file"` // archive name in the source
	SHA256 string `json:"sha256"`
	// Standalone is a program that runs on its own (the diagram renderer):
	// it needs neither the daemon nor the Node runtime it runs on.
	Standalone bool `json:"standalone,omitempty"`
}

// ReadRelease reads dir/release.json and checks it fits this computer.
func ReadRelease(dir string) (Release, error) {
	var r Release
	data, err := os.ReadFile(filepath.Join(dir, "release.json"))
	if err != nil {
		return r, fmt.Errorf("not a herdr-tools release folder: %w", err)
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return r, fmt.Errorf("release.json: %w", err)
	}
	if r.Version == "" || r.API < 1 {
		return r, fmt.Errorf("release.json: no version or api")
	}
	if r.OS != runtime.GOOS || r.Arch != runtime.GOARCH {
		return r, fmt.Errorf("this release is for %s/%s, this computer is %s/%s", r.OS, r.Arch, runtime.GOOS, runtime.GOARCH)
	}
	return r, nil
}

// PackageNames lists the LSP packages, sorted.
func (r Release) PackageNames() []string {
	names := make([]string, 0, len(r.LSP.Packages))
	for n := range r.LSP.Packages {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}
