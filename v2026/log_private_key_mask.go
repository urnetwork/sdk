//go:build !sidecar_page

package sdk

// Masks a private key in PEM, which a log holds over several lines, in the exports
// and the log uploads (connect.LogPrivateKeyScrubber).

import (
	"bufio"
	"io"

	"github.com/urnetwork/connect/v2026"
)

// mask for the lines of one log, in their order: a private key that starts in one
// is masked in the next ones. Each log takes its own.
func (self *logRedactor) linesOf(mask func(string) string) func(string) string {
	if !self.settings.MaskSecrets {
		return mask
	}
	privateKey := &connect.LogPrivateKeyScrubber{}
	return func(line string) string {
		return mask(privateKey.ScrubLine(line))
	}
}

// reader, a section of a log that may start inside a private key, without what is
// left there of the key (connect.LogWithoutCutPrivateKey).
func (self *logRedactor) withoutCutPrivateKey(reader *bufio.Reader) io.Reader {
	if !self.settings.MaskSecrets {
		return reader
	}
	return connect.LogWithoutCutPrivateKey(reader)
}
