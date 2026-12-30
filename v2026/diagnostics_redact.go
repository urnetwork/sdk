package sdk

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/urnetwork/connect/v2026"
)

// The pieces the ipv6 pattern is assembled from: one hex group, the dotted
// quad an ipv4-mapped literal ends with, either of those, and an optional
// zone.
const (
	addrGroup = `[0-9a-fA-F]{1,4}`
	addrQuad  = `\d{1,3}(?:\.\d{1,3}){3}`
	addrPart  = `(?:` + addrQuad + `|` + addrGroup + `)`
	addrZone  = `(?:%[0-9a-zA-Z._-]{1,16})?`
)

// The patterns the redactor rewrites. Everything else in a line -- timestamps,
// the file:line header, component tags, counters, message text -- is left
// exactly as written, so a redacted bundle is still readable as a log.
//
// Each compiles on first use: a process that never redacts a log does not
// carry them from init (the ios network extension's memory budget).
var (
	// dotted-quad with an optional :port
	redactIPv4Pattern = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}\b(?::\d{1,5})?`)
	})
	// uuid, the shape of client, network, device and instance ids
	redactUUIDPattern = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`\b[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}\b`)
	})
	// ipv6, bracketed with an optional :port or bare, with an optional zone
	// and an optional trailing dotted quad for the ipv4-mapped forms.
	//
	// The pattern is loose in the MIDDLE and strict at the EDGES, and the
	// split is what makes both halves of the job hold at once.
	//
	// Loose in the middle: a bare candidate is any run of hex groups joined by
	// ':' or '::', down to two groups, and isAddrLiteral decides what is
	// really an address. That is what admits the compressed literals
	// netip.Addr.String() prints -- 2001::1, fd00::1234, fe80::1, ::1 -- which
	// an older three-colon floor missed entirely. Parsing the candidate
	// protects a glog HH:MM:SS timestamp exactly, since 12:34:56 is not an
	// address, and it is also what keeps a bracketed counter like [10] or [42]
	// from being rewritten as one.
	//
	// Strict at the edges: a bare candidate begins at a word boundary on a hex
	// group, or on the '::' of a leading compression, and it ends on a group,
	// on a dotted quad, or on the '::' of a trailing compression -- never on a
	// bare ':'. An edge that over-matches is unrecoverable in a way a middle
	// that over-matches is not: swallowing the ':' beside an address makes the
	// whole span unparseable, and a rejected span is skipped whole, so the
	// address inside it goes out in the clear. That is what a pattern without
	// these anchors did to "dial 2001:db8::1: connection refused" and
	// "{Ip:2001:db8::1 Port:443}", the two commonest address shapes in a Go
	// network log.
	redactIPv6Pattern = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(
			`\[[0-9a-fA-F:.]{2,45}` + addrZone + `\](?::\d{1,5})?` +
				`|\b` + addrGroup + `(?:(?::{1,2}` + addrPart + `){1,7}(?:::|\b)|::)` + addrZone +
				`|::` + addrPart + `(?::{1,2}` + addrPart + `){0,6}\b` + addrZone)
	})

	// the byte-slice renderings, which carry neither a dot nor a colon and so
	// are invisible to both patterns above.
	//
	// fmt prints an address as a bracketed list of space-separated decimal
	// BYTES whenever it cannot reach a String method: a [4]byte or [16]byte
	// field (connect.Ip4Path and connect.Ip6Path hold their source and
	// destination in exactly those), a []byte, or a net.IP in an unexported
	// field, whose method fmt may not call. A REDACTED bundle exported from a
	// real device carried 25 distinct destination addresses in this form,
	// hundreds of times each, while every dotted-quad rendering of the same
	// addresses was masked and the bundle's own README asserted that addresses
	// were replaced by tokens.
	//
	// What was verified, by printing this tree's own types:
	//
	//	Ip4Path           %v  {tcp [0 0 0 0] 0 [17 23 18 34] 443 }
	//	Ip6Path           %v  {tcp [0 ...] 0 [32 1 13 184 0 0 0 0 0 0 0 0 0 0 0 1] 443 }
	//	struct{ip net.IP} %v  {[0 0 0 0 0 0 0 0 0 0 255 255 17 23 18 34] 443}
	//
	// So the ipv6 rendering is SIXTEEN groups and not eight: net.IP, [16]byte
	// and their kin hold one BYTE per element, not one hex group. The third
	// line is why sixteen groups are not an ipv6-only concern -- net.ParseIP
	// returns the 16-byte representation for an ipv4 address too, so an ipv4
	// destination can reach the log as a 16-group v4-mapped list, which
	// canonicalAddr unmaps so it tokenises as the ipv4 address it is.
	//
	// Loose in the middle like the pattern above, and strict at BOTH edges
	// unlike it: four to sixteen groups are offered and only four and sixteen
	// can parse, so a five-element byte slice is matched and handed straight
	// back untouched. Looseness costs nothing here because the brackets make
	// the span exact -- unlike a bare ipv6 candidate this one cannot swallow
	// the character beside an address, so a rejected span provably holds no
	// address rendering inside it and the fail-safe search does not apply.
	//
	// One consequence worth naming: ANY sixteen bytes are a valid ipv6
	// address, so a sixteen-byte identifier printed this way -- a connect.Id
	// in an unexported field, say, which fmt cannot call String on either --
	// is masked as an address rather than as an id. That is the safe
	// direction, and a bundle where an id reads as <addr:...> is a labelling
	// wart, not a leak.
	redactAddrBytesPattern = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`\[\d{1,3}(?: \d{1,3}){3,15}\]`)
	})
)

// matchAddr resolves one candidate match to the address it renders, in any of
// the forms the patterns can hand it: bare, bracketed, bracketed with a port,
// a dotted quad with a port, or a bracketed list of decimal bytes.
//
// This is the guard that lets the patterns be generous. Timestamps, bracketed
// counters, hex-looking tags and byte slices that are not addresses reach it
// and are rejected, so timestamps, component tags, counters and message
// structure survive verbatim.
func matchAddr(match string) (netip.Addr, bool) {
	if addr, ok := addrFromByteList(match); ok {
		return addr, true
	}
	host := match
	if strings.HasPrefix(host, "[") {
		// [addr] or [addr]:port -- what follows the closing bracket is a port
		// and says nothing about whether the inside is an address
		end := strings.LastIndex(host, "]")
		if end <= 1 {
			return netip.Addr{}, false
		}
		host = host[1:end]
	} else if i := strings.LastIndex(host, ":"); 0 < i && strings.Contains(host[:i], ".") {
		// a dotted quad with a trailing :port. Only the v4 pattern and the
		// ipv4-mapped tail can produce one; bare ipv6 is matched without a
		// port, so nothing here can strip a group off a real address.
		host = host[:i]
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	return addr, true
}

// addrFromByteList parses the byte-slice rendering of an address -- the
// "[17 23 18 34]" and sixteen-group forms redactAddrBytesPattern offers -- and
// reports whether the candidate really is one.
//
// The candidate is turned back into TEXT and handed to netip, the same way
// every other shape here defers the decision to the parser instead of
// re-deciding what an address is. A list of any length but four or sixteen is
// not an address in any rendering fmt produces, so it is rejected on length
// before that.
func addrFromByteList(match string) (netip.Addr, bool) {
	inner, ok := strings.CutPrefix(match, "[")
	if !ok {
		return netip.Addr{}, false
	}
	inner, ok = strings.CutSuffix(inner, "]")
	if !ok {
		return netip.Addr{}, false
	}
	groups := strings.Split(inner, " ")
	switch len(groups) {
	case 4:
		// rebuilding the dotted quad also hands netip the two rejections this
		// arm would otherwise have to make itself: a group over 255, and a
		// leading zero, which fmt never prints for a byte
		addr, err := netip.ParseAddr(strings.Join(groups, "."))
		if err != nil {
			return netip.Addr{}, false
		}
		return addr, true
	case 16:
		var ip [16]byte
		for i, group := range groups {
			if 1 < len(group) && group[0] == '0' {
				// the leading zero netip rejects in a dotted quad, so both
				// arms agree on what a printed byte looks like
				return netip.Addr{}, false
			}
			b, err := strconv.ParseUint(group, 10, 8)
			if err != nil {
				return netip.Addr{}, false
			}
			ip[i] = byte(b)
		}
		return netip.AddrFrom16(ip), true
	}
	return netip.Addr{}, false
}

// maskedAddr reports whether an address that parsed is one this redactor
// masks.
//
// The unspecified address -- 0.0.0.0, ::, and the all-zero byte lists they
// print as -- is deliberately NOT masked, in any rendering. It is the zero
// value of an address field and the wildcard bind, so it names no host,
// belongs to nobody, and is a constant every reader already knows: a token
// over it protects nothing, since it would be the same token on every line of
// every bundle for a value anyone can guess in one try.
//
// What masking it would cost is real. The line
//
//	[multi]max source count 3 = {tcp [0 0 0 0] 0 [17 23 18 34] 443 }
//
// says no source was recorded. Put a token on both halves and it says a
// source WAS recorded and hides which -- not a redaction of the truth but a
// change to it. The placeholder is also the commonest address-shaped thing in
// these logs, so masking it would add a token to nearly every line and bury
// the addresses that do matter.
//
// The exported bundle's README states this exception, so the bundle's own
// description of itself stays exactly true.
func maskedAddr(addr netip.Addr) bool {
	// Unmap first: ::ffff:0.0.0.0 is the same wildcard, and netip compares
	// the 4-byte and 16-byte forms as different addresses.
	return !addr.Unmap().IsUnspecified()
}

// canonicalAddr is the text an address token is derived from.
//
// One address is one token however the log spelled it. The token used to be
// hmac'd over the matched TEXT, so the byte-slice and dotted-quad renderings
// of one destination -- and "1.2.3.4" against "1.2.3.4:443" -- came out as
// different tokens, and a reader could not follow one flow across the two
// spellings the same file uses. Hashing the parsed address instead makes
// every rendering of it agree.
//
// Unmap is part of the canonical form because the v4-mapped renderings name
// the same host as the dotted quad: an unexported net.IP field prints an ipv4
// destination as a 16-byte v4-mapped list, and "::ffff:1.2.3.4" is a literal
// net itself prints. The zone is NOT stripped: two links' fe80::1 are two
// different hosts.
func canonicalAddr(addr netip.Addr) string {
	return addr.Unmap().String()
}

// longestAddrLiteral returns the bounds of the longest address literal inside
// one candidate span, or an empty range when the span holds none.
//
// It is what makes the rejection path fail safe. A span that does not parse
// whole is written back verbatim and the scan resumes past it, so whatever the
// span swallowed is never reconsidered -- an over-match leaks, it does not
// merely add noise. So instead of trusting the pattern to be exact, a
// rejected span is searched: every substring that begins and ends on a group
// boundary (the span's own ends, and either side of a ':' or a bracket) is
// parsed, and the longest that parses wins. "2001:db8::1::2" is not an
// address, and neither is "[2001:db8::1::2]:443", but the address inside each
// is still masked.
//
// It searches only for the textual literals, since the byte-slice pattern is
// exact at both edges and can leave nothing over: a bracketed list that does
// not parse holds no address rendering, and hunting a four-group window inside
// a five-group slice would be pure over-redaction.
//
// The search is bounded by the span, which the pattern holds well under a
// hundred characters, and it neither recurses nor rescans its own output, so
// redaction stays one pass over the line and always terminates.
func longestAddrLiteral(candidate string) (int, int) {
	// the ends of the span, and either side of every separator the patterns
	// can leave inside one
	bounds := []int{0}
	for i := 0; i < len(candidate); i += 1 {
		switch candidate[i] {
		case ':', '[', ']':
			bounds = append(bounds, i, i+1)
		}
	}
	bounds = append(bounds, len(candidate))

	start, end := 0, 0
	for _, lo := range bounds {
		for _, hi := range bounds {
			if hi-lo <= end-start {
				continue
			}
			addr, err := netip.ParseAddr(candidate[lo:hi])
			if err == nil && maskedAddr(addr) {
				start, end = lo, hi
			}
		}
	}
	return start, end
}

type logRedactorSettings struct {
	// The domains a masked line keeps as written: URnetwork's own
	// (connect.ScrubLogDomainsFunc).
	LogDomainSettings *connect.LogDomainSettings
	// Bytes. The shortest registered secret literal (registerLogSecretLiteral)
	// a masked line loses: a shorter one would mask ordinary text, and a
	// space's EnvSecret is far longer. Non-positive masks every literal.
	SecretLiteralMinLength int
	// Whether the secrets that a line names, such as a sign-in code, are masked
	// (maskSecrets).
	MaskSecrets bool
}

func defaultLogRedactorSettings() *logRedactorSettings {
	return &logRedactorSettings{
		LogDomainSettings:      connect.DefaultLogDomainSettings(),
		SecretLiteralMinLength: 8,
		MaskSecrets:            true,
	}
}

// logRedactor maps sensitive values to stable per-export tokens.
//
// Stability within one export is what keeps a redacted bundle useful: the same
// address reads as the same token on every line, so a flow can still be
// followed. The salt is random per export and is never written into the bundle
// or logged, so tokens cannot be correlated between bundles or reversed.
//
// Not safe for concurrent use: an export or an upload masks its files one line
// at a time, and every token reuses one hash.
type logRedactor struct {
	settings *logRedactorSettings
	// the hmac of the salt, reset for each token
	mac hash.Hash
	// where the hmac's sum is written, so a token allocates only its text
	sum []byte
	// where an id's canonical text is written to be hashed
	idText [36]byte
}

// newLogRedactor creates a redactor with a fresh, random per-export salt. It
// fails closed: when crypto/rand cannot supply real randomness, it returns an
// error instead of substituting anything derived from process-constant state
// (like the log paths). A path-derived salt would be the same for every
// bundle this install ever exports, letting tokens be correlated across
// bundles -- exactly the property redaction exists to prevent -- so there is
// no safe fallback here, only success or an error.
func newLogRedactor() (*logRedactor, error) {
	return newLogRedactorWithSettings(defaultLogRedactorSettings())
}

func newLogRedactorWithSettings(settings *logRedactorSettings) (*logRedactor, error) {
	salt := make([]byte, 32)
	if _, err := rand.Read(salt); err != nil {
		return nil, fmt.Errorf("generating redaction salt: %w", err)
	}
	return &logRedactor{
		settings: settings,
		mac:      hmac.New(sha256.New, salt),
		sum:      make([]byte, 0, sha256.Size),
	}, nil
}

// The 12 hex digits of value's token: the start of the salt's hmac of value.
func (self *logRedactor) tokenDigits(value []byte) [12]byte {
	self.mac.Reset()
	self.mac.Write(value)
	self.sum = self.mac.Sum(self.sum[:0])
	var digits [12]byte
	hex.Encode(digits[:], self.sum[:6])
	return digits
}

// The token of value: prefix, the start of the salt's hmac of value in hex,
// and ">".
func (self *logRedactor) token(prefix string, value string) string {
	digits := self.tokenDigits([]byte(value))
	return prefix + string(digits[:]) + ">"
}

// token, for a value and a result in bytes.
func (self *logRedactor) tokenBytes(prefix string, value []byte) []byte {
	digits := self.tokenDigits(value)
	token := make([]byte, 0, len(prefix)+len(digits)+1)
	token = append(token, prefix...)
	token = append(token, digits[:]...)
	return append(token, '>')
}

// The token of an id, given as its 16 bytes (connect.ScrubLogIdsFunc): over
// its canonical text, so one id is one token however it was cased.
func (self *logRedactor) idToken(value []byte) []byte {
	encodeUuidTo(&self.idText, [16]byte(value))
	return self.tokenBytes("<id:", self.idText[:])
}

// redactLine rewrites one line. It is applied to EVERY line of a log file,
// including the plaintext header block, the rotation footer, and backtrace
// continuation lines, which carry no [IWEF] header prefix -- so it must never
// depend on a line being a well-formed glog entry.
//
// Ids are found as the server's logs find them (connect.ScrubLogIdsFunc): a
// uuid touching a letter or an underscore, as in network_<id>, is an id too,
// which the word-bounded redactUUIDPattern missed. An id inside an email is
// masked in place, and the email is otherwise kept (redactIdentifier). A
// base64url JSON token is masked whole, as its encoding carries ids, and so is
// every other secret, by the name it is written under (maskSecrets) or as a part of a
// network space's address (maskSecretLiterals). Every
// other identifier is left as written here; maskLogLine masks those.
func (self *logRedactor) redactLine(line string) string {
	text := []byte(self.maskSecretLiterals(line))
	if self.settings.MaskSecrets {
		text = self.maskSecrets(text)
	}
	text = connect.ScrubLogIdsFunc(text, self.redactIdentifier)
	return string(self.redactAddrsThenIds(text, self.redactIdentifier))
}

// redactAddrs, and the identifiers in what it changed found again: an
// identifier glued to an address, as in `<uuid>192.0.2.1`, is not one while
// the address follows it, and stands apart once the address is masked, as the
// server's and the lb's scrubs find it (server scrub.go ScrubLogLine).
func (self *logRedactor) redactAddrsThenIds(text []byte, redactIdentifier func(connect.LogIdKind, []byte) []byte) []byte {
	masked := self.redactAddrs(text)
	if !bytes.Equal(masked, text) {
		masked = connect.ScrubLogIdsFunc(masked, redactIdentifier)
	}
	return masked
}

// What the redacted export writes for an identifier connect.ScrubLogIdsFunc
// found: an id's token; a base64url JSON token's token, the one maskLogLine
// writes, since its encoding carries ids and a JWT is a credential; an email
// as written but for the ids and tokens inside it, as in
// <id>@relay.example.com, which the recognizer takes along with the email; and
// any other identifier as written.
func (self *logRedactor) redactIdentifier(kind connect.LogIdKind, value []byte) []byte {
	switch kind {
	case connect.LogIdKindId:
		return self.idToken(value)
	case connect.LogIdKindToken:
		return self.tokenBytes("<"+string(kind)+":", value)
	case connect.LogIdKindEmail:
		// neither side of the @ holds another, so neither is an email again
		at := bytes.LastIndexByte(value, '@')
		if at < 0 {
			return value
		}
		localPart := connect.ScrubLogIdsFunc(value[:at], self.redactIdentifier)
		domain := connect.ScrubLogIdsFunc(value[at+1:], self.redactIdentifier)
		email := make([]byte, 0, len(localPart)+1+len(domain))
		email = append(email, localPart...)
		email = append(email, '@')
		return append(email, domain...)
	}
	return value
}

// Every address in text as its token (addrToken). A pattern that cannot mask
// an address in text (logAddrCandidates) is not run, so a line with no
// address, as most lines are, is not searched.
func (self *logRedactor) redactAddrs(text []byte) []byte {
	candidates := logAddrCandidates(text)
	if !candidates.byteList && !candidates.ipv6 && !candidates.ipv4 {
		return text
	}
	return []byte(replaceAddrs(string(text), candidates, self.addrToken))
}

// Every address the given patterns find in line, as mask writes it. The three
// address patterns are disjoint by construction: a byte-slice list holds
// neither a dot nor a colon, and neither of the other two can match across a
// space. So the order among them is free, and no pattern can see another's
// output -- a token is "<addr:" plus hex, which has no bracket, no dot, and no
// hex group ending on a colon.
func replaceAddrs(line string, patterns logAddrPatterns, mask func(string) string) string {
	if patterns.byteList {
		line = redactAddrBytesPattern().ReplaceAllStringFunc(line, mask)
	}
	if patterns.ipv6 {
		// from the start of an address whose first group is glued onto the
		// word before it
		line = replaceAddrMatches(line, line, redactIPv6Pattern(), gluedIPv6Start, mask)
	}
	if patterns.ipv4 {
		line = replaceIPv4Addrs(line, mask)
	}
	return line
}

// Every match of pattern in search, a copy of line at the same offsets, as
// mask writes the addresses of line it covers (replaceAddrMatch), from where
// start moves its start to, unless start is nil. The search goes on where the
// text a match covered ends, as from the start of a text, so an address right
// after one it grew over is found as the server's and the lb's scans find it.
func replaceAddrMatches(line string, search string, pattern *regexp.Regexp, start func(line string, from int, start int, end int) int, mask func(string) string) string {
	var replaced strings.Builder
	copied := 0
	for copied < len(line) {
		match := pattern.FindStringIndex(search[copied:])
		if match == nil {
			break
		}
		if replaced.Len() == 0 {
			replaced.Grow(len(line))
		}
		matchStart, matchEnd := copied+match[0], copied+match[1]
		if start != nil {
			matchStart = start(line, copied, matchStart, matchEnd)
		}
		replaced.WriteString(line[copied:matchStart])
		copied = replaceAddrMatch(&replaced, line, matchStart, matchEnd, mask)
	}
	if copied == 0 {
		return line
	}
	replaced.WriteString(line[copied:])
	return replaced.String()
}

// Writes the addresses of the match line[start:end] as mask writes them, and
// returns where the text they cover ends. A match that is an address whole,
// with its brackets, port or zone, as mask writes it, and then each address
// it grows over (growLogAddrSpan). A match that is not, a span the pattern
// took in more than an address with, read up to its zone as the server's and
// the lb's scans read text: each address in it, grown over the ones it
// overlaps, as mask writes it, and the rest as written, so no group of one is
// written back. A zone is text that stays, and a dotted quad in one is the
// dotted quad pattern's (logAddrPatterns), as it was when an address was
// looked for only between a span's colons (longestAddrLiteral).
func replaceAddrMatch(replaced *strings.Builder, line string, start int, end int, mask func(string) string) int {
	match := line[start:end]
	if _, ok := matchAddr(match); ok {
		replaced.WriteString(mask(match))
		// an address that overlaps this one starts before its port, its zone
		// or its closing bracket
		addrEnd := end
		if i := strings.LastIndexByte(match, ':'); 0 < i && strings.Contains(match[:i], ".") {
			addrEnd = start + i
		}
		if i := strings.IndexByte(match, '%'); 0 <= i {
			addrEnd = start + i
		}
		if match[0] == '[' {
			addrEnd = start
		}
		grown, reach := growLogAddrSpan(line, start, addrEnd, end)
		for _, addr := range grown {
			replaced.WriteString(mask(line[addr[0]:addr[1]]))
		}
		return reach
	}
	scanEnd := end
	if i := strings.IndexByte(match, '%'); 0 <= i {
		scanEnd = start + i
	}
	copied := start
	for {
		addrStart, addrEnd := nextLogAddr(line, copied, scanEnd)
		if addrStart < 0 {
			break
		}
		replaced.WriteString(line[copied:addrStart])
		replaced.WriteString(mask(line[addrStart:addrEnd]))
		grown, reach := growLogAddrSpan(line, addrStart, addrEnd, addrEnd)
		for _, addr := range grown {
			replaced.WriteString(mask(line[addr[0]:addr[1]]))
		}
		copied = reach
	}
	if copied < end {
		replaced.WriteString(line[copied:end])
		copied = end
	}
	return copied
}

// The addresses a span of line that starts at start and ends at end grows
// over, as the server's and the lb's scans grow one (server scrub_addrs.go
// nextAddr), and where it ends then: each address that starts inside the
// span, before limit at first, and ends past it, the one that ends furthest
// first, so no octet or group of an address that overlaps the span is left
// beside its tokens. 1.25.3.192.0.2.1 holds 1.25.3.192 and 192.0.2.1.
func growLogAddrSpan(line string, start int, limit int, end int) ([][2]int, int) {
	var grown [][2]int
	scan := newLogAddrScan(line, start)
	reach, reachStart := end, -1
	for p := start + 1; p < limit; p += 1 {
		if addrStart, addrEnd := scan.at(p); 0 <= addrStart && reach < addrEnd {
			reach, reachStart = addrEnd, addrStart
		}
		if p+1 == limit && 0 <= reachStart {
			grown = append(grown, [2]int{reachStart, reach})
			limit = reach
			reachStart = -1
		}
	}
	return grown, reach
}

// The first address in line that starts at or after from and before to, the
// longest that starts there, [start, end), or -1, -1 when there is none.
func nextLogAddr(line string, from int, to int) (int, int) {
	scan := newLogAddrScan(line, from)
	for p := from; p < to; p += 1 {
		if start, end := scan.at(p); 0 <= start {
			return start, end
		}
	}
	return -1, -1
}

// The places in a text where an address can start, as the server's and the
// lb's scans have them (server scrub_addrs.go nextAddr), read one after
// another from from, which counts as a start of text.
type logAddrScan struct {
	text string
	from int
	// the run of hex digits the place last read is in
	hexStart int
	hexEnd   int
}

func newLogAddrScan(text string, from int) *logAddrScan {
	scan := &logAddrScan{
		text:     text,
		from:     from,
		hexStart: from,
		hexEnd:   from,
	}
	for scan.hexEnd < len(text) && isLogHexDigit(text[scan.hexEnd]) {
		scan.hexEnd += 1
	}
	return scan
}

// The longest address that starts at p, [start, end), or -1, -1. An ipv4
// address starts at a digit that does not follow a digit; an ipv6 address at
// the last four of a run of hex digits that a colon follows, or with its
// "::", the last two of a run of colons, whose first is the text's.
func (self *logAddrScan) at(p int) (int, int) {
	c := self.text[p]
	if !isLogHexDigit(c) {
		if c == ':' && (p == self.from || self.text[p-1] != ':') {
			colonsEnd := p + 1
			for colonsEnd < len(self.text) && self.text[colonsEnd] == ':' {
				colonsEnd += 1
			}
			if 2 <= colonsEnd-p {
				ellipsis := colonsEnd - 2
				if n, _ := logIPv6Length(self.text[ellipsis:min(len(self.text), ellipsis+logAddrMaxTextLength)]); 0 < n {
					return min(p+1, ellipsis), ellipsis + n
				}
			}
		}
		return -1, -1
	}
	if p != self.from && !isLogHexDigit(self.text[p-1]) {
		self.hexStart, self.hexEnd = p, p+1
		for self.hexEnd < len(self.text) && isLogHexDigit(self.text[self.hexEnd]) {
			self.hexEnd += 1
		}
	}
	window := self.text[p:min(len(self.text), p+logAddrMaxTextLength)]
	if '0' <= c && c <= '9' && (p == self.from || !('0' <= self.text[p-1] && self.text[p-1] <= '9')) {
		if n := logIPv4Length(window); 0 < n {
			return p, p + n
		}
	}
	if p == max(self.hexStart, self.hexEnd-4) && self.hexEnd < len(self.text) && self.text[self.hexEnd] == ':' {
		if n, _ := logIPv6Length(window); 0 < n {
			return p, p + n
		}
	}
	return -1, -1
}

// The longest text an address is written with, an ipv6 address that ends in
// a dotted quad (45 bytes). A fact of the formats.
const logAddrMaxTextLength = 45

// The length of the longest prefix of text that netip.ParseAddr reads as an
// ipv4 address, or 0 (server scrub_addrs.go matchIPv4): four fields of digits
// split by dots, each under 256 and without a leading zero.
func logIPv4Length(text string) int {
	i := 0
	for field := 0; ; field += 1 {
		fieldStart := i
		value := 0
		for i < len(text) && '0' <= text[i] && text[i] <= '9' {
			// "0" is a field and "01" is not
			if fieldStart < i && value == 0 {
				break
			}
			value = value*10 + int(text[i]-'0')
			if 255 < value {
				break
			}
			i += 1
		}
		if i == fieldStart {
			return 0
		}
		if field == 3 {
			// the last field ends where it stops being one
			return i
		}
		if len(text) <= i || text[i] != '.' {
			return 0
		}
		i += 1
	}
}

// The length of the longest prefix of text that netip.ParseAddr reads as an
// ipv6 address without a zone, or 0, and how far it read (server
// scrub_addrs.go matchIPv6): groups of one to four hex digits split by
// colons, eight of them, or fewer with the one "::" standing for at least one
// zero group; an embedded ipv4 address may replace the last two groups and
// ends the address.
func logIPv6Length(text string) (int, int) {
	best := 0
	groups := 0
	ellipsis := false
	i := 0
	if 2 <= len(text) && text[0] == ':' && text[1] == ':' {
		ellipsis = true
		i = 2
		best = 2
	}
	for groups < 8 {
		groupStart := i
		for i < len(text) && i-groupStart < 4 && isLogHexDigit(text[i]) {
			i += 1
		}
		if i == groupStart {
			break
		}
		if i < len(text) && text[i] == '.' && (ellipsis && groups <= 5 || !ellipsis && groups == 6) {
			if n := logIPv4Length(text[groupStart:]); 0 < n {
				return groupStart + n, groupStart + n
			}
		}
		groups += 1
		if ellipsis && groups < 8 || !ellipsis && groups == 8 {
			best = i
		}
		if len(text) <= i || text[i] != ':' {
			break
		}
		if i+1 < len(text) && text[i+1] == ':' {
			if ellipsis {
				break
			}
			ellipsis = true
			i += 2
			if groups < 8 {
				best = i
			}
			continue
		}
		i += 1
	}
	return best, i
}

func isLogHexDigit(b byte) bool {
	return '0' <= b && b <= '9' || 'a' <= b && b <= 'f' || 'A' <= b && b <= 'F'
}

// Where the ipv6 address that ends with the match line[start:end] starts, at
// or after from: start, or the start of its first group when that is glued
// onto the word before it, as in deadbeef2001:db8::3. The pattern begins at a
// word boundary, so it passes over a glued group and matches from the
// group's colon on, db8::3, leaving the group in the clear. The group is
// taken back only when it is four hex digits that begin an address on the
// wire -- 2000::/3, fc00::/7, fe80::/10, ff00::/8 -- and the address with it
// parses: a word that ends in hex letters or digits before a colon, as in
// Remote:2001:db8::1, Interface:fe80::1 or eth0:fe80::1, is a label.
func gluedIPv6Start(line string, from int, start int, end int) int {
	groupEnd := start
	if !strings.HasPrefix(line[start:end], "::") {
		if !strings.Contains("0123456789abcdefABCDEF", line[start:start+1]) || start < 1 || line[start-1] != ':' {
			return start
		}
		groupEnd = start - 1
	}
	groupStart := groupEnd - 4
	if groupStart < from {
		return start
	}
	group, err := strconv.ParseUint(line[groupStart:groupEnd], 16, 16)
	if err != nil {
		return start
	}
	switch {
	case 0x2000 <= group && group <= 0x3fff:
	case 0xfc00 <= group && group <= 0xfdff:
	case 0xfe80 <= group && group <= 0xfebf:
	case 0xff00 <= group:
	default:
		return start
	}
	if _, ok := matchAddr(line[groupStart:end]); !ok {
		return start
	}
	return groupStart
}

// Every dotted quad in line, as mask writes it, including one glued onto a
// word, as in abc192.0.2.1, peer_192.0.2.1 or 192.0.2.1ms, which the
// pattern's word boundaries pass over. Those are found by the pattern in a
// copy of what is left whose letters and underscores are spaces, at the same
// offsets, so only a digit beside a quad keeps it from being one. The glued
// search runs second, so a quad that is found either way, as in
// en0.192.0.2.4, is found as the pattern alone finds it, not as 0.192.0.2;
// and only where a quad is left (hasQuadRun), so a line whose quads the
// pattern found, as most are, is searched once.
func replaceIPv4Addrs(line string, mask func(string) string) string {
	line = replaceAddrMatches(line, line, redactIPv4Pattern(), nil, mask)
	if !hasQuadRun(line) {
		return line
	}
	unglued := []byte(line)
	for i, b := range unglued {
		if b == '_' || 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z' {
			unglued[i] = ' '
		}
	}
	return replaceAddrMatches(line, string(unglued), redactIPv4Pattern(), nil, mask)
}

// Whether line holds a run of digits and dots with three dots, as every
// dotted quad is (logAddrPatterns.ipv4).
func hasQuadRun(line string) bool {
	dotCount := 0
	for i := 0; i < len(line); i += 1 {
		switch b := line[i]; {
		case b == '.':
			dotCount += 1
			if dotCount == 3 {
				return true
			}
		case '0' <= b && b <= '9':
		default:
			dotCount = 0
		}
	}
	return false
}

// Which address patterns could mask something in a text: each is necessary,
// never sufficient, so a pattern not run could not have masked anything.
type logAddrPatterns struct {
	// redactAddrBytesPattern: a decimal byte list starts with a '[' before a
	// digit
	byteList bool
	// redactIPv6Pattern: an ipv6 literal is a run of hex digits, colons and
	// dots with a "::" or seven colons (eight groups), or six colons and a
	// dotted quad after them; and the pattern masks a dotted quad only inside
	// brackets or after a colon, as in [192.0.2.1]:443 or a:192.0.2.1, never a
	// quad that begins its run, as in 192.0.2.1:443
	ipv6 bool
	// redactIPv4Pattern: a dotted quad is a run of digits and dots with three
	// dots
	ipv4 bool
}

// The patterns that could mask something in text (logAddrPatterns). The
// commonest line, whose only colons are its time's (12:00:00.123456) and its
// file's (transfer.go:1234), needs none, and the commonest address,
// 192.0.2.1:443, needs only the dotted quad's.
func logAddrCandidates(text []byte) logAddrPatterns {
	var patterns logAddrPatterns
	i := 0
	for i < len(text) {
		b := text[i]
		if b == '[' && i+1 < len(text) && '0' <= text[i+1] && text[i+1] <= '9' {
			patterns.byteList = true
		}
		if !isLogAddrLiteralByte(b) {
			i += 1
			continue
		}
		bracketed := 0 < i && text[i-1] == '['
		colonCount := 0
		// the dots of the run of digits and dots the scan is in
		quadDotCount := 0
		for ; i < len(text) && isLogAddrLiteralByte(text[i]); i += 1 {
			switch c := text[i]; {
			case c == ':':
				colonCount += 1
				quadDotCount = 0
				if i+1 < len(text) && text[i+1] == ':' {
					patterns.ipv6 = true
				}
			case c == '.':
				quadDotCount += 1
				if quadDotCount == 3 {
					patterns.ipv4 = true
					if bracketed || 0 < colonCount {
						patterns.ipv6 = true
					}
				}
			case '0' <= c && c <= '9':
			default:
				// a hex letter ends a run of digits and dots
				quadDotCount = 0
			}
		}
		// a quad after six colons is a quad after a colon, above
		if 7 <= colonCount {
			patterns.ipv6 = true
		}
		if patterns.byteList && patterns.ipv6 && patterns.ipv4 {
			break
		}
	}
	return patterns
}

// The bytes an address literal is written with: hex digits, colons and dots.
var logAddrLiteralBytes = func() [256]bool {
	var literalBytes [256]bool
	for _, b := range []byte("0123456789abcdefABCDEF:.") {
		literalBytes[b] = true
	}
	return literalBytes
}()

func isLogAddrLiteralByte(b byte) bool {
	return logAddrLiteralBytes[b]
}

// addrToken rewrites a candidate address match, and leaves anything that is
// not an address exactly as it was.
func (self *logRedactor) addrToken(match string) string {
	if addr, ok := matchAddr(match); ok {
		if !maskedAddr(addr) {
			// the unspecified placeholder, which is left as written
			return match
		}
		return self.token("<addr:", canonicalAddr(addr))
	}
	// Not an address whole. Either the span is a lookalike the pattern was
	// generous enough to offer -- a timestamp, a counter, a byte slice that is
	// not an address -- and holds no address at all, or it took in more than
	// the address inside it, in which case the address is masked and the
	// surplus is written back untouched.
	start, end := longestAddrLiteral(match)
	if start == end {
		return match
	}
	addr, ok := matchAddr(match[start:end])
	if !ok {
		return match
	}
	return match[:start] + self.token("<addr:", canonicalAddr(addr)) + match[end:]
}
