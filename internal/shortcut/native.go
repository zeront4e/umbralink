package shortcut

// Launch describes the umbralink executable and profile a native shortcut
// must start. The configured URI is deliberately absent.
type Launch struct {
	Executable string // absolute path to the umbralink binary
	Profile    string // absolute client data directory
	WorkDir    string // private cache for generated icons
}

// Native installs and removes operating-system shortcuts. Implementations
// contain only the shortcut id and launch command, never the configured URI.
type Native interface {
	// Platform names the native mechanism for user-facing messages.
	Platform() string
	// Supported reports whether this host can create native shortcuts.
	Supported() bool
	// Install creates or replaces the native shortcut.
	Install(rec Shortcut) error
	// Remove deletes the native shortcut. Removing an absent entry is not an
	// error.
	Remove(id string) error
	// Exists reports whether the native entry is currently present.
	Exists(id string) bool
}

type unsupportedNative struct {
	platform string
}

func (u unsupportedNative) Platform() string { return u.platform }
func (u unsupportedNative) Supported() bool  { return false }
func (u unsupportedNative) Install(Shortcut) error {
	return ErrUnsupported
}
func (u unsupportedNative) Remove(string) error { return nil }
func (u unsupportedNative) Exists(string) bool  { return false }
