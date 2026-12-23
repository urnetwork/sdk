//go:build !sidecar_page

package sdk

// Masks a private key in PEM, which a log holds over several lines, each of them
// read alone by the other masks (maskSecrets). Between its two markers,
// "-----BEGIN RSA PRIVATE KEY-----" and "-----END", every line is replaced; the
// lines with the markers stay. An OpenVPN config's own keys (OpenVPN Static key V1,
// OpenVPN tls-crypt-v2 client key) are written the same way and masked too.

import (
	"bufio"
	"io"
	"strings"
)

// What stands for a part of a private key. It has no digits of its own: the same
// key is written with its lines elsewhere.
const logPrivateKeyMask = "<secret:private-key>"

// The most lines after a key's first marker that are masked when its second one
// is missing: a log was cut there, or a message only names the marker. An RSA key
// of 8192 bits has about 100, and a PGP block with subkeys several times that.
const logPrivateKeyMaxLineCount = 500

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

// reader, a section of a log that may start inside a private key, whose first
// marker is before it: when its first lines hold only base64, up to a marker that
// ends a private key, they are the rest of that key and leave masked.
func (self *logRedactor) withoutCutPrivateKey(reader *bufio.Reader) io.Reader {
	if !self.settings.MaskSecrets {
		return reader
	}
	lines, masked := &strings.Builder{}, &strings.Builder{}
	for range logPrivateKeyMaxLineCount {
		line, err := reader.ReadString('\n')
		lines.WriteString(line)
		body, end, ends := strings.Cut(line, "-----END ")
		if !isLogBase64(strings.TrimSpace(body)) {
			break
		}
		if strings.TrimSpace(body) != "" {
			masked.WriteString(logPrivateKeyMask)
		}
		if ends {
			if label, _, ok := strings.Cut(end, "-----"); !ok || !isLogPrivateKeyLabel(label) {
				break
			}
			masked.WriteString("-----END " + end)
			return io.MultiReader(strings.NewReader(masked.String()), reader)
		}
		if err != nil {
			break
		}
		masked.WriteString("\n")
	}
	return io.MultiReader(strings.NewReader(lines.String()), reader)
}

func isLogBase64(text string) bool {
	for i := range len(text) {
		c := text[i]
		if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '+' || c == '/' || c == '=') {
			return false
		}
	}
	return true
}

func isLogPrivateKeyLabel(label string) bool {
	return strings.Contains(label, "PRIVATE KEY") || strings.HasPrefix(label, "OpenVPN ")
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
	write := func(part string) {
		if inKey && strings.TrimSpace(part) != "" {
			part = logPrivateKeyMask
		}
		masked.WriteString(part)
	}
	written := 0
	for from := 0; ; {
		start, end, begins := logPrivateKeyMarker(text, from)
		if start < 0 {
			break
		}
		from = end
		if begins {
			// also in an open key, whose own end is missing: this key's lines count anew
			write(text[written:start])
			masked.WriteString(text[start:end])
			written = end
			inKey = true
			self.lineCount = logPrivateKeyMaxLineCount
		} else if inKey {
			write(text[written:start])
			written = start
			inKey = false
			self.lineCount = 0
		}
	}
	write(text[written:])
	masked.WriteString(line[len(text):])
	return masked.String()
}

// The next marker in text from from on, [start, end), or -1: one that begins a
// private key, or one that ends anything, of which the first word is enough.
func logPrivateKeyMarker(text string, from int) (start int, end int, begins bool) {
	const dashes, begin, finish = "-----", "-----BEGIN ", "-----END "
	for start = from; ; start += 1 {
		i := strings.Index(text[start:], dashes)
		if i < 0 {
			return -1, -1, false
		}
		start += i
		if strings.HasPrefix(text[start:], finish) {
			return start, start + len(finish), false
		}
		if strings.HasPrefix(text[start:], begin) {
			labelStart := start + len(begin)
			label, _, ok := strings.Cut(text[labelStart:min(labelStart+logPemLabelMaxLength+len(dashes), len(text))], dashes)
			if ok && isLogPrivateKeyLabel(label) {
				return start, labelStart + len(label) + len(dashes), true
			}
		}
	}
}
