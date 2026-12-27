package sdk

// The masks of one line of a log that leaves the device, in every build: the uploads and exports of a device's files
// (log_special_files.go, log_upload.go), and the lines that ur.io's page keeps in its memory.

import (
	"bytes"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/urnetwork/connect"
)

// An email address, which a log line or an exception message can carry and
// the redacted export does not mask. connect.ScrubLogIdsFunc finds the
// addresses a mail server delivers to; this finds the rest, such as a local
// part that ends with a dot. Compiled on first use, so it is not carried from
// init (the ios network extension's memory budget).
var logEmailPattern = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}`)
})

// Literals no masked line may carry: each network space's EnvSecret, which
// rides as a path segment of the space's derived service urls (ServiceUrl),
// and the path segments, query values and user info of its explicit ones
// (NetworkSpaceValues.ApiUrl and PlatformUrl), where their caller put the
// secret. An error that quotes a url carries them. A space registers them
// when it is built (registerLogSecretLiteralsOfUrls), they stay registered
// for the process's life, and maskLogLine writes <env-secret> in their place.
var logSecretLiterals struct {
	stateLock sync.Mutex
	values    []string
}

func registerLogSecretLiteral(secret string) {
	if secret == "" {
		return
	}
	logSecretLiterals.stateLock.Lock()
	defer logSecretLiterals.stateLock.Unlock()
	if !slices.Contains(logSecretLiterals.values, secret) {
		logSecretLiterals.values = append(logSecretLiterals.values, secret)
	}
}

// Registers a space's secrets (logSecretLiterals): its EnvSecret, and in each
// of its service urls, derived or explicit, every path segment, every query
// value (a bare query key too), and the user info, each as written and
// unescaped. A url that does not parse adds nothing, as it reaches no server.
func registerLogSecretLiteralsOfUrls(envSecret string, serviceUrls ...string) {
	registerLogSecretLiteral(envSecret)
	register := func(escaped string, unescape func(string) (string, error)) {
		registerLogSecretLiteral(escaped)
		if unescaped, err := unescape(escaped); err == nil {
			registerLogSecretLiteral(unescaped)
		}
	}
	for _, serviceUrl := range serviceUrls {
		u, err := url.Parse(serviceUrl)
		if err != nil {
			continue
		}
		for _, segment := range strings.Split(u.EscapedPath(), "/") {
			register(segment, url.PathUnescape)
		}
		for _, pair := range strings.Split(u.RawQuery, "&") {
			if _, value, ok := strings.Cut(pair, "="); ok {
				register(value, url.QueryUnescape)
			} else {
				register(pair, url.QueryUnescape)
			}
		}
		if u.User != nil {
			registerLogSecretLiteral(u.User.Username())
			if password, ok := u.User.Password(); ok {
				registerLogSecretLiteral(password)
			}
		}
	}
}

// line with every registered secret literal of at least the settings' length
// as <env-secret>.
func (self *logRedactor) maskSecretLiterals(line string) string {
	logSecretLiterals.stateLock.Lock()
	values := logSecretLiterals.values
	logSecretLiterals.stateLock.Unlock()
	for _, secret := range values {
		if len(secret) < self.settings.SecretLiteralMinLength {
			continue
		}
		line = strings.ReplaceAll(line, secret, "<env-secret>")
	}
	return line
}

// Masks one line of a file that leaves the device masked: the owner's host
// name in glog's header, the previous and next logs' paths, glog file names
// and the account folder in a path (connect.ScrubDeviceLogLine); every
// identifier the server's logs recognize (connect.ScrubLogIdsFunc): an email
// as <email>, and an id, a wallet, a chain hash, a payment id or a phone
// number as a token of this upload or export, <kind:...>; every address, as a
// token too (redactAddrs); every domain but URnetwork's own, the sites the
// person looked up, as <domain:...> (owner, 2026-12-08: "Mask them
// everywhere"); a network space's secrets as <env-secret>; and every other
// secret, such as a sign-in code, by the name it is written under (maskSecrets).
//
// The line is scanned once for each: one identifier pass, which masks the ids
// the redacted export masks, and a search by pattern only where a line can
// hold what it finds (an email the recognizer leaves, an address).
func (self *logRedactor) maskLogLine(line string) string {
	text := []byte(self.maskSecretLiterals(line))
	if self.settings.MaskSecrets {
		text = self.maskSecrets(text)
	}
	text = connect.ScrubDeviceLogLine(text)
	text = connect.ScrubLogIdsFunc(text, self.maskIdentifier)
	if bytes.IndexByte(text, '@') >= 0 {
		text = logEmailPattern().ReplaceAll(text, []byte("<email>"))
	}
	text = self.redactAddrsThenIds(text, self.maskIdentifier)
	text = connect.ScrubLogDomainsFunc(text, self.settings.LogDomainSettings, self.domainToken)
	return string(text)
}

// What a masked line writes for an identifier connect.ScrubLogIdsFunc found:
// an email as <email>, and any other as its token, <kind:...>.
func (self *logRedactor) maskIdentifier(kind connect.LogIdKind, value []byte) []byte {
	switch kind {
	case connect.LogIdKindEmail:
		return []byte("<email>")
	case connect.LogIdKindId:
		return self.idToken(value)
	}
	return self.tokenBytes("<"+string(kind)+":", value)
}

// The token of a domain name a masked line writes.
func (self *logRedactor) domainToken(domain []byte) []byte {
	return self.tokenBytes("<domain:", domain)
}
