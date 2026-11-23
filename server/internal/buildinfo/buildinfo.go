// Package buildinfo exposes version metadata injected at link time via -ldflags
// (pilot plan Task 10). Without ldflags (local `go run` / `go test`), Version defaults to
// "dev".
package buildinfo

import "strings"

// Set at build time with:
//
//	-ldflags "-X github.com/cendoryx/cendoryx/server/internal/buildinfo.Version=..."
var (
	Version = "dev"
	Commit  = ""
	BuiltAt = ""
)

// Info describes the running binary.
type Info struct {
	Version string `json:"version"`
	Commit  string `json:"commit,omitempty"`
	BuiltAt string `json:"built_at,omitempty"`
}

// Current returns the build metadata embedded in this binary.
func Current() Info {
	v := strings.TrimSpace(Version)
	if v == "" {
		v = "dev"
	}
	return Info{
		Version: v,
		Commit:  strings.TrimSpace(Commit),
		BuiltAt: strings.TrimSpace(BuiltAt),
	}
}
