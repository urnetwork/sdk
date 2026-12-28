//go:build !ios && !sidecar_page

package sdk

import (
	"os"
	"runtime/pprof"
)

// The goroutine profile aggregated by stack (debug=1): one record per
// distinct stack with its goroutine count. Behind `!ios` like the heap
// profile writers (memory_stats_pprof.go): runtime/pprof stays out of the iOS
// extension. The file is private (0600) and replaces any file at path.
func writeGoroutineProfile(path string) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if err := file.Chmod(0o600); err != nil {
		file.Close()
		return err
	}
	writeErr := pprof.Lookup("goroutine").WriteTo(file, 1)
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}
