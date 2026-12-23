//go:build !sidecar_page

package sdk

// Masks the secrets in a log line that have no shape of their own: a sign-in
// code, a wallet's signature, a payment's client secret, a balance code. The
// redacted export and the log uploads run it (redactLine, maskLogLine). A JWT
// is found by its form instead (connect.LogIdKindToken).
//
// A secret is found by the name that the sources write it under, in the three
// ways they write one:
//
//   - a link's parameter, ?auth_code=<value>, also where the link is itself a
//     parameter (%3Fauth_code%3D) or in json (\u0026auth_code=)
//   - json, "auth_code":"<value>", also json quoted inside json
//   - a printed struct, AuthCodeLoginArgs{AuthCode:<value>,}, a bundle
//     {auth_code=<value>} or a data class (authCode=<value>)
//
// A name counts only whole, so country_code and "code = 13" are not read as a
// code, and a bare code or cs counts only as a link's parameter. A name that is
// also used for other things, such as token, needs a value that looks
// generated (isLogSecretGenerated). Four secrets carry their own name and are
// found anywhere: Stripe's client secrets, a Team's invitations, auth keys and
// SCIM bearers, and api keys.
//
// One pass over the line, which allocates nothing when there is no secret, as
// in most lines.

import (
	"bytes"
)

type logSecretKind int

const (
	// the name says that the value is a secret: every value but a word for none
	logSecretKindAny logSecretKind = iota + 1
	// as any, and the value is words with a space between them
	logSecretKindWords
	// the name is used for other things too: only a value that looks generated
	logSecretKindGenerated
	// as generated, and only as a link's parameter
	logSecretKindLinkParameter
)

// The names, in lower case without "_" and "-", so that auth_code, authCode and
// AuthCode are one.
var logSecretNameKinds = map[string]logSecretKind{
	"adoptcode":                 logSecretKindWords,
	"adoptsecret":               logSecretKindAny,
	"authcode":                  logSecretKindAny,
	"balancecode":               logSecretKindAny,
	"clientsecret":              logSecretKindAny,
	"codeverifier":              logSecretKindAny,
	"currentcode":               logSecretKindAny,
	"envsecret":                 logSecretKindAny,
	"ephemeralkeysecret":        logSecretKindAny,
	"invitebearer":              logSecretKindAny,
	"mnemonic":                  logSecretKindWords,
	"newcode":                   logSecretKindAny,
	"password":                  logSecretKindAny,
	"paymentintentclientsecret": logSecretKindAny,
	"presharedkey":              logSecretKindAny,
	"privatekey":                logSecretKindAny,
	"providesecretkey":          logSecretKindAny,
	"resetcode":                 logSecretKindAny,
	"scimbearer":                logSecretKindAny,
	"seedphrase":                logSecretKindWords,
	"setupintentclientsecret":   logSecretKindAny,
	"sharecode":                 logSecretKindWords,
	"verifycode":                logSecretKindAny,

	"accesstoken":     logSecretKindGenerated,
	"apikey":          logSecretKindGenerated,
	"authjwt":         logSecretKindGenerated,
	"authkey":         logSecretKindGenerated,
	"authtoken":       logSecretKindGenerated,
	"byclientjwt":     logSecretKindGenerated,
	"byjwt":           logSecretKindGenerated,
	"childjwt":        logSecretKindGenerated,
	"clientsignature": logSecretKindGenerated,
	"encryptionkey":   logSecretKindGenerated,
	"hotkeysignature": logSecretKindGenerated,
	"idtoken":         logSecretKindGenerated,
	"jwt":             logSecretKindGenerated,
	"purchasetoken":   logSecretKindGenerated,
	"secret":          logSecretKindGenerated,
	"signature":       logSecretKindGenerated,
	"sockettoken":     logSecretKindGenerated,
	"statustoken":     logSecretKindGenerated,
	"token":           logSecretKindGenerated,
	"usertoken":       logSecretKindGenerated,
	"walletsignature": logSecretKindGenerated,

	// an oauth return's code, and the pay page's client secret
	"code": logSecretKindLinkParameter,
	"cs":   logSecretKindLinkParameter,
}

// The longest name as it is written, with its separators.
const logSecretNameMaxLength = 32

// The shortest value that looks generated: every code and token of ours, of
// Apple's, Google's, Microsoft's and Stripe's is longer.
const logSecretGeneratedMinLength = 16

// Words that stand for no value.
var logSecretNoValues = map[string]bool{
	"<nil>": true, "empty": true, "expired": true, "false": true, "invalid": true,
	"missing": true, "nil": true, "none": true, "null": true, "required": true,
	"true": true, "undefined": true, "unset": true,
}

// The bytes a secret is looked for at: what stands between a name and its
// value, and a byte of each secret that carries its own name.
var logSecretMarks = func() (marks [256]bool) {
	for _, b := range []byte("=:%_u") {
		marks[b] = true
	}
	return
}()

// text with every secret as its token, <secret:...>: the same secret is the same
// token throughout one export or upload. The result is text itself when it has
// none.
func (self *logRedactor) maskSecrets(text []byte) []byte {
	var masked []byte
	copied := 0
	for i := 0; i < len(text); i += 1 {
		if !logSecretMarks[text[i]] {
			continue
		}
		start, end := logSecretAt(text, copied, i)
		if start < 0 {
			continue
		}
		if masked == nil {
			masked = make([]byte, 0, len(text)+32)
		}
		masked = append(masked, text[copied:start]...)
		masked = append(masked, self.tokenBytes("<secret:", text[start:end])...)
		copied = end
		i = end - 1
	}
	if masked == nil {
		return text
	}
	return append(masked, text[copied:]...)
}

// The secret that the byte at i marks, [start, end), or -1, -1. Nothing before
// from is a part of it.
func logSecretAt(text []byte, from int, i int) (int, int) {
	switch text[i] {
	case '=', ':':
		return logNamedSecret(text, from, i, i+1)
	case '%':
		// a parameter's = in a link that is itself a parameter
		if i+2 < len(text) && text[i+1] == '3' && text[i+2]|0x20 == 'd' {
			return logNamedSecret(text, from, i, i+3)
		}
	case '_':
		return logStripeSecret(text, from, i)
	case 'u':
		return logPrefixedSecret(text, from, i)
	}
	return -1, -1
}

// The value from valueStart on of the name that ends at nameEnd, when the name
// is a secret's and the value can be one.
func logNamedSecret(text []byte, from int, nameEnd int, valueStart int) (int, int) {
	separator := text[nameEnd]
	// a json name's closing quote, and the backslashes before it when the json
	// is itself in a string
	quoted, escapeCount := false, 0
	if from < nameEnd && text[nameEnd-1] == '"' {
		quoted = true
		nameEnd -= 1
		for from < nameEnd && text[nameEnd-1] == '\\' {
			nameEnd -= 1
			escapeCount += 1
		}
	}
	nameStart := nameEnd
	for from < nameStart && isLogSecretNameByte(text[nameStart-1]) {
		nameStart -= 1
		if logSecretNameMaxLength < nameEnd-nameStart {
			return -1, -1
		}
	}
	place, nameStart := logSecretPlaceOf(text, from, nameStart)
	if place == logSecretPlaceNone || quoted && text[max(nameStart-1, 0)] != '"' {
		return -1, -1
	}
	kind := logSecretNameKindOf(text[nameStart:nameEnd])
	if kind == 0 {
		return -1, -1
	}

	if place != logSecretPlaceStruct {
		start, end := valueStart, logLinkValueEnd(text, valueStart, place == logSecretPlaceEncodedLink)
		if isLogSecretValue(kind, text[start:end]) && !isLogTokenForm(text, start, end) {
			return start, end
		}
		return -1, -1
	}
	if kind == logSecretKindLinkParameter {
		return -1, -1
	}
	start := valueStart
	for start < len(text) && text[start] == ' ' {
		start += 1
	}
	if open := start + escapeCount; open < len(text) && text[open] == '"' && isLogBackslashes(text[start:open]) {
		start = open + 1
		end := logQuotedValueEnd(text, start, escapeCount)
		value := text[start:end]
		if kind == logSecretKindGenerated && !isLogSecretGenerated(value) ||
			len(value) == 0 || isLogMask(value) || isLogTokenForm(text, start, end) {
			return -1, -1
		}
		return start, end
	}
	if !quoted && start != valueStart || separator == '%' {
		// a sentence, as in "invalid token: expected 3 parts"
		return -1, -1
	}
	end := logStructValueEnd(text, start)
	if !isLogSecretValue(kind, text[start:end]) || isLogTokenForm(text, start, end) {
		return -1, -1
	}
	if kind == logSecretKindWords {
		end = logWordsEnd(text, end)
	}
	return start, end
}

type logSecretPlace int

const (
	logSecretPlaceNone logSecretPlace = iota
	logSecretPlaceLink
	logSecretPlaceEncodedLink
	logSecretPlaceStruct
)

// Where a name that starts at nameStart is written, by what stands before it,
// and where the name starts then: the F of an encoded ? is no part of it.
func logSecretPlaceOf(text []byte, from int, nameStart int) (logSecretPlace, int) {
	before := func(mark string, at int) bool {
		return from <= at-len(mark) && string(text[at-len(mark):at]) == mark
	}
	if nameStart == from {
		return logSecretPlaceStruct, nameStart
	}
	switch text[nameStart-1] {
	case '?', '&', '#':
		return logSecretPlaceLink, nameStart
	case '3':
		if nameStart < len(text) && text[nameStart]|0x20 == 'f' && before("%3", nameStart) {
			return logSecretPlaceEncodedLink, nameStart + 1
		}
		if before("%23", nameStart) {
			return logSecretPlaceEncodedLink, nameStart
		}
	case '6':
		if before("%26", nameStart) {
			return logSecretPlaceEncodedLink, nameStart
		}
		if before(`\u0026`, nameStart) {
			return logSecretPlaceLink, nameStart
		}
	case ';':
		if before("&amp;", nameStart) {
			return logSecretPlaceLink, nameStart
		}
	case ' ', '\t', '"', '\'', '{', '(', '[', ',':
		return logSecretPlaceStruct, nameStart
	}
	return logSecretPlaceNone, nameStart
}

// The kind of a name as it is written, or 0.
func logSecretNameKindOf(name []byte) logSecretKind {
	var plain [logSecretNameMaxLength]byte
	n := 0
	for _, b := range name {
		if b != '_' && b != '-' {
			plain[n] = b | 0x20
			n += 1
		}
	}
	return logSecretNameKinds[string(plain[:n])]
}

func isLogSecretNameByte(b byte) bool {
	return 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z' || b == '_' || b == '-'
}

// Whether a value that is not in quotes is a secret of kind.
func isLogSecretValue(kind logSecretKind, value []byte) bool {
	switch kind {
	case logSecretKindAny, logSecretKindWords:
		return 0 < len(value) && !logSecretNoValues[string(value)]
	}
	return isLogSecretGenerated(value)
}

// Whether a value looks made by a machine and not written by a person: long,
// without a space, and with a digit, or without a small letter, or very long.
func isLogSecretGenerated(value []byte) bool {
	if len(value) < logSecretGeneratedMinLength {
		return false
	}
	digit, small, underscore := false, false, false
	for _, b := range value {
		switch {
		case b == ' ':
			return false
		case '0' <= b && b <= '9':
			digit = true
		case 'a' <= b && b <= 'z':
			small = true
		case b == '_':
			underscore = true
		}
	}
	return digit || !underscore && (!small || 40 <= len(value))
}

// Whether connect.ScrubLogIdsFunc finds the value by its form, and names it a
// token: one that begins eyJ and isn't inside a longer run, as it is after an
// encoded =, %3D.
func isLogTokenForm(text []byte, start int, end int) bool {
	if end-start < logSecretGeneratedMinLength || !bytes.HasPrefix(text[start:end], []byte("eyJ")) {
		return false
	}
	return start == 0 || !isLogAlphanumericByte(text[start-1]) && text[start-1] != '-' && text[start-1] != '_'
}

// Whether value is a mask already, <secret:...> or <env-secret>.
func isLogMask(value []byte) bool {
	if len(value) < 3 || 32 < len(value) || value[0] != '<' || value[len(value)-1] != '>' {
		return false
	}
	for _, b := range value[1 : len(value)-1] {
		if !('a' <= b && b <= 'z' || '0' <= b && b <= '9' || b == ':' || b == '-') {
			return false
		}
	}
	return true
}

func isLogBackslashes(text []byte) bool {
	for _, b := range text {
		if b != '\\' {
			return false
		}
	}
	return true
}

// Where a link parameter's value that starts at start ends. A link that is
// itself a parameter ends its values at an encoded separator too.
func logLinkValueEnd(text []byte, start int, encoded bool) int {
	end := start
	for end < len(text) {
		b := text[end]
		if b <= ' ' || b == '&' || b == '#' || b == '?' || b == '"' || b == '\'' || b == '<' || b == '>' || b == '\\' || b == '`' {
			break
		}
		if encoded && b == '%' && end+2 < len(text) {
			if c := text[end+2] | 0x20; text[end+1] == '2' && (text[end+2] == '6' || text[end+2] == '3') || text[end+1] == '3' && c == 'f' {
				break
			}
		}
		end += 1
	}
	// a sentence's own marks after the link
	for start < end && bytes.IndexByte([]byte(").],;}"), text[end-1]) >= 0 {
		end -= 1
	}
	return end
}

// Where a printed struct's value that starts at start ends. An = ends it too,
// but for those that pad base64.
func logStructValueEnd(text []byte, start int) int {
	end := start
	for end < len(text) && !isLogStructValueEndByte(text[end]) {
		if text[end] == '=' {
			padEnd := end + 1
			for padEnd < len(text) && text[padEnd] == '=' {
				padEnd += 1
			}
			if padEnd < len(text) && !isLogStructValueEndByte(text[padEnd]) {
				return end
			}
			return padEnd
		}
		end += 1
	}
	return end
}

func isLogStructValueEndByte(b byte) bool {
	if b <= ' ' {
		return true
	}
	switch b {
	case ',', ';', '&', '"', '\'', '<', '>', '\\', '`', '(', ')', '[', ']', '{', '}':
		return true
	}
	return false
}

// Where the words of a phrase end whose first word ends at end: before the next
// field's name, which has a capital or a mark in it.
func logWordsEnd(text []byte, end int) int {
	for end < len(text) && text[end] == ' ' {
		next := end + 1
		for next < len(text) && 'a' <= text[next] && text[next] <= 'z' {
			next += 1
		}
		if next == end+1 || next < len(text) && !isLogStructValueEndByte(text[next]) {
			break
		}
		end = next
	}
	return end
}

// Where the quoted value that starts at start ends: at the quote that has the
// opening quote's backslashes, or at the end of a line that was cut short.
func logQuotedValueEnd(text []byte, start int, escapeCount int) int {
	backslashCount := 0
	for end := start; end < len(text); end += 1 {
		switch text[end] {
		case '\\':
			backslashCount += 1
			continue
		case '"':
			if backslashCount%(2*(escapeCount+1)) == escapeCount {
				return end - escapeCount
			}
		case '\n', '\r':
			return end
		}
		backslashCount = 0
	}
	return len(text)
}

// Stripe's client secret whose _secret_ starts at i, whole: pi_<id>_secret_<key>,
// and the same of a setup intent (seti_) and a checkout session (cs_live_).
func logStripeSecret(text []byte, from int, i int) (int, int) {
	mark := []byte("_secret_")
	if !bytes.HasPrefix(text[i:], mark) {
		return -1, -1
	}
	start := i
	for from < start && isLogAlphanumericByte(text[start-1]) {
		start -= 1
	}
	if i-start < 8 || start == from || text[start-1] != '_' {
		return -1, -1
	}
	// the object's prefix, with its mode
	prefixStart := max(from, start-16)
	for prefixStart < start && (text[start-1] == '_' || 'a' <= text[start-1] && text[start-1] <= 'z') {
		start -= 1
	}
	end := i + len(mark)
	for end < len(text) && (isLogAlphanumericByte(text[end]) || text[end] == '%' || text[end] == '_') {
		end += 1
	}
	if end-i-len(mark) < 8 {
		return -1, -1
	}
	return start, end
}

// The secret at i that begins with its own name: a Team's ur-invite-, ur-scim-
// and ur-authkey-, which can have its bundle after a #, and an api key's urn_.
func logPrefixedSecret(text []byte, from int, i int) (int, int) {
	if i+1 >= len(text) || text[i+1] != 'r' || from < i && isLogAlphanumericByte(text[i-1]) {
		return -1, -1
	}
	keyStart := -1
	for _, prefix := range []string{"ur-invite-", "ur-authkey-", "ur-scim-", "urn_"} {
		if len(prefix) <= len(text)-i && string(text[i:i+len(prefix)]) == prefix {
			keyStart = i + len(prefix)
		}
	}
	if keyStart < 0 {
		return -1, -1
	}
	end := keyStart
	for end < len(text) && (isLogAlphanumericByte(text[end]) || text[end] == '-') {
		end += 1
	}
	if !isLogSecretGenerated(text[keyStart:end]) {
		return -1, -1
	}
	if end < len(text) && text[end] == '#' {
		for end += 1; end < len(text) && (isLogAlphanumericByte(text[end]) || bytes.IndexByte([]byte("-_.="), text[end]) >= 0); end += 1 {
		}
	}
	return i, end
}

func isLogAlphanumericByte(b byte) bool {
	return 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z' || '0' <= b && b <= '9'
}
