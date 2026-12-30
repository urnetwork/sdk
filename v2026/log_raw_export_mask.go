//go:build !sidecar_page

package sdk

// What the raw export masks: the secrets that a person signs in with, and nothing
// else. Addresses, ports, ids and every other byte stay as the log holds them, the
// ends of its lines and a last line without one included.

import (
	"bufio"
	"bytes"
	"cmp"
	"io"
	"slices"
	"strings"

	"github.com/urnetwork/connect/v2026"
)

// How every base64url JSON token begins: {" in base64.
const logJsonTokenStart = "eyJ"

// The most bytes of one line, as in the redacted export (zipWriteEntrySplit).
const logRawLineMaxByteCount = 4 * 1024 * 1024

// One log's bytes, with the secrets of its lines masked, read a line at a time. A
// line of more than logRawLineMaxByteCount bytes ends it with bufio.ErrTooLong.
func (self *logRedactor) withoutSecrets(log io.Reader) io.Reader {
	scanner := bufio.NewScanner(log)
	scanner.Split(scanLinesWithEnds)
	scanner.Buffer(make([]byte, 0, 64*1024), logRawLineMaxByteCount)
	return &logSecretsReader{scanner: scanner, mask: self.linesOf(self.maskLineSecrets)}
}

// bufio.ScanLines that keeps each line's end.
func scanLinesWithEnds(data []byte, atEOF bool) (int, []byte, error) {
	if i := bytes.IndexByte(data, '\n'); 0 <= i {
		return i + 1, data[:i+1], nil
	}
	if atEOF && 0 < len(data) {
		return len(data), data, nil
	}
	return 0, nil, nil
}

type logSecretsReader struct {
	scanner *bufio.Scanner
	mask    func(line string) string
	// what is left to read of the last line
	line string
}

func (self *logSecretsReader) Read(p []byte) (int, error) {
	for self.line == "" {
		if !self.scanner.Scan() {
			if err := self.scanner.Err(); err != nil {
				return 0, err
			}
			return 0, io.EOF
		}
		self.line = self.mask(self.scanner.Text())
	}
	n := copy(p, self.line)
	self.line = self.line[n:]
	return n, nil
}

// line, with or without its end, with its secrets (maskSecretLiterals, maskSecrets) and
// JWTs as tokens.
func (self *logRedactor) maskLineSecrets(line string) string {
	text := strings.TrimRight(line, "\r\n")
	return self.maskJsonTokens(string(self.maskSecrets([]byte(self.maskSecretLiterals(text))))) + line[len(text):]
}

// text with each token that connect finds (connect.LogIdKindToken) as the token the
// other exports write for it. What else connect finds stays: it gives an id without
// how it was written, so the text is not taken from it.
func (self *logRedactor) maskJsonTokens(text string) string {
	if !strings.Contains(text, logJsonTokenStart) {
		return text
	}
	var tokens []string
	// a token has no @, and one before an email's would be read as the email
	for part := range strings.SplitSeq(text, "@") {
		connect.ScrubLogIdsFunc([]byte(part), func(kind connect.LogIdKind, value []byte) []byte {
			if kind == connect.LogIdKindToken {
				tokens = append(tokens, string(value))
			}
			return value
		})
	}
	if len(tokens) == 0 {
		return text
	}
	// the longest first: one that another begins with would leave the rest of it
	slices.SortFunc(tokens, func(a string, b string) int { return cmp.Compare(len(b), len(a)) })
	replacements := make([]string, 0, 2*len(tokens))
	for _, token := range tokens {
		replacements = append(replacements, token, self.token("<"+string(connect.LogIdKindToken)+":", token))
	}
	return strings.NewReplacer(replacements...).Replace(text)
}
