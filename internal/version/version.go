// Package version holds build identification for umbralink.
package version

const (
	// Name is the application name.
	Name = "umbralink"
)

// Version is the semantic version of the application. Override at build
// time with -ldflags "-X github.com/zeront4e/umbralink/internal/version.Version=..."
// (must be a variable, not a const, for -X to apply).
var Version = "2.0.1"
