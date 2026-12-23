//go:build !sidecar_page

package sdk

// Masks a private key in PEM, which a log holds over several lines, each of them
// read alone by the other masks (maskSecrets). Between its two markers,
// "-----BEGIN RSA PRIVATE KEY-----" and "-----END", every line is replaced; the
// lines with the markers stay. An OpenVPN config's own keys (OpenVPN Static key V1,
// OpenVPN tls-crypt-v2 client key) are written the same way and masked too.

import (
	"strings"
)

// What stands for a part of a private key. It has no digits of its own: the same
// key is written with its lines elsewhere.
const logPrivateKeyMask = "<secret:private-key>"

// The most lines after a key's first marker that are masked when its second one
// is missing: a log was cut there, or a message only names the marker.
const logPrivateKeyMaxLineCount = 100

// The longest name of a marker, between BEGIN and its dashes.
const logPemLabelMaxLength = 64

// mask for the lines of one log, in their order: a private key that starts in one
// is masked in the next ones. Each log takes its own.
func (self *logRedactor) linesOf(mask func(string) string) func(string) string {
	if !self.settings.MaskSecrets {
		return mask
	}
	privateKey := &logPrivateKeyLines{}
	return func(line string) string {
		return mask(privateKey.maskLine(line))
	}
}

type logPrivateKeyLines struct {
	// how many of the next lines may be the key's, 0 outside one
	lineCount int
}

// line, with or without its newline, without what it holds of a private key.
func (self *logPrivateKeyLines) maskLine(line string) string {
	if self.lineCount == 0 && !strings.Contains(line, "-----BEGIN ") {
		return line
	}
	inKey := 0 < self.lineCount
	if inKey {
		self.lineCount -= 1
	}
	text := strings.TrimRight(line, "\r\n")
	masked := &strings.Builder{}
	writeKey := func(part string) {
		if strings.TrimSpace(part) != "" {
			part = logPrivateKeyMask
		}
		masked.WriteString(part)
	}
	for {
		if inKey {
			end := strings.Index(text, "-----END ")
			if end < 0 {
				writeKey(text)
				break
			}
			writeKey(text[:end])
			text = text[end:]
			inKey = false
			self.lineCount = 0
		}
		markerEnd := logPrivateKeyMarkerEnd(text)
		if markerEnd < 0 {
			masked.WriteString(text)
			break
		}
		masked.WriteString(text[:markerEnd])
		text = text[markerEnd:]
		inKey = true
		self.lineCount = logPrivateKeyMaxLineCount
	}
	masked.WriteString(line[len(strings.TrimRight(line, "\r\n")):])
	return masked.String()
}

// Where the first marker in text that begins a private key ends, or -1.
func logPrivateKeyMarkerEnd(text string) int {
	const begin, dashes = "-----BEGIN ", "-----"
	for from := 0; ; {
		i := strings.Index(text[from:], begin)
		if i < 0 {
			return -1
		}
		labelStart := from + i + len(begin)
		labelLength := strings.Index(text[labelStart:], dashes)
		if labelLength < 0 {
			return -1
		}
		label := text[labelStart : labelStart+labelLength]
		if labelLength <= logPemLabelMaxLength && (strings.Contains(label, "PRIVATE KEY") || strings.HasPrefix(label, "OpenVPN ")) {
			return labelStart + labelLength + len(dashes)
		}
		from = labelStart + labelLength
	}
}
