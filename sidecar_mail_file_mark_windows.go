//go:build !ios_extension

package sdk

import (
	"os"
)

// Marks a file as one from the internet, so Windows warns before it runs and Office
// opens it without its macros. A copy of the file keeps the mark. A disk that holds
// no such marks takes the file without one.
func sidecarMailFileMark(path string) {
	os.WriteFile(path+":Zone.Identifier", []byte("[ZoneTransfer]\r\nZoneId=3\r\n"), 0o600)
}
