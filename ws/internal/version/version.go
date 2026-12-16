// Package version names the herdr-tools build and the API its CLIs offer the
// mods. A mod asks a CLI for its version once and refuses one whose API
// is not the one it was written for: mods and CLIs come from one release.
package version

// API is the version of what the CLIs offer the mods: their commands and the
// shape of their JSON. Raise it with any change a mod of the previous API
// would misread, and raise API in shared/tools.js with it.
const API = 13

// Version is the release, set when building:
// -ldflags "-X herdr-tools/ws/internal/version.Version=0.2.0".
var Version = "dev"

// Info is the JSON output of the version command.
type Info struct {
	Version string `json:"version"`
	API     int    `json:"api"`
}

// Get returns this build's Info.
func Get() Info { return Info{Version: Version, API: API} }
