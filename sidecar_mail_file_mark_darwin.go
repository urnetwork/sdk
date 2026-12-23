//go:build !ios_extension && !ios

package sdk

import (
	"fmt"
	"time"

	"golang.org/x/sys/unix"
)

// Marks a file as one from the internet, so macOS checks and asks before it opens.
// A copy of the file keeps the mark. A disk that holds no such marks takes the file
// without one.
func sidecarMailFileMark(path string) {
	unix.Setxattr(path, "com.apple.quarantine", fmt.Appendf(nil, "0081;%08x;URnetwork;", time.Now().Unix()), 0)
}
