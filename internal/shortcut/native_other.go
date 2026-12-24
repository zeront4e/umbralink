//go:build !linux && !windows && !android

package shortcut

// NewNative returns an unsupported backend on hosts without a shortcut
// implementation.
func NewNative(Launch) Native {
	return unsupportedNative{platform: "this operating system"}
}
