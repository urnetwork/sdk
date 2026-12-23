//go:build !ios_extension && !windows && !(darwin && !ios) && (!js || sidecar_page)

package sdk

// Marks a file as one from a stranger, where the system has such a mark. This one
// has none.
func sidecarMailFileMark(path string) {}
