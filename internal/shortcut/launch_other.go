//go:build !android

package shortcut

// LaunchQueue is only used on Android. Desktop activations arrive through
// the single-instance endpoint.
func LaunchQueue(string, <-chan struct{}) <-chan string {
	return nil
}
