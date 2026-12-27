//go:build !sidecar_page

package sdk

// Where a sign-up came from (connect api/bringyour.yml NetworkAcquisition):
// the `acquisition` of a network create. ur.io sends what the visitor's tab
// saw on its first page (react/src/lib/acquisition.js); an app sends the
// campaign labels of the store install that brought it, which on Android is
// the Play install referrer (ParsePlayInstallReferrer).
//
// First-party and coarse: only the allowlisted fields, each normalized with
// the server's rules (server model/network_acquisition_model.go), which
// applies them again to whatever arrives.
//   - channel: "web" or "play".
//   - utm_source, utm_medium, utm_campaign, utm_content, utm_term: lowercase,
//     whitespace as "_", 1 to 64 characters of [a-z0-9._-], and nothing that
//     reads as an id or a token (a UUID, or a run of 16 or more letters and
//     digits with a digit among them).
//   - referrer_host: a bare public host, lowercase, without a leading "www.".
//   - landing_path: a path without its query or fragment, at most 4 segments
//     of [a-z0-9._~-] and 128 characters, an id segment as "-".
// A click id (gclid, fbclid, msclkid), a cookie, a visitor or device id, an
// address or a user agent is never read. The app keeps the value only until
// its first sign-in (Encode, DecodeNetworkAcquisition), and the api sends it
// normalized with every network create (Api.NetworkCreate).
//
// Functions are safe for concurrent use.

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"
)

// The channels an acquisition names.
const (
	NetworkAcquisitionChannelWeb  = "web"
	NetworkAcquisitionChannelPlay = "play"
)

// The format's bounds (connect api/bringyour.yml NetworkAcquisition).
const (
	networkAcquisitionHostMaxLength   = 128
	networkAcquisitionPathMaxLength   = 128
	networkAcquisitionPathMaxSegments = 4
	// a run of letters and digits this long, with a digit in it, reads as an
	// id or a token rather than a word
	networkAcquisitionIdRunLength = 16
)

// Each compiles on first use: a process that never records an acquisition
// does not carry them from init (the ios network extension's memory budget).
var (
	networkAcquisitionValuePattern = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^[a-z0-9._-]{1,64}$`)
	})
	networkAcquisitionHostPattern = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^[a-z0-9.-]+$`)
	})
	networkAcquisitionHostLabelPattern = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	})
	networkAcquisitionPathSegmentPattern = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^[a-z0-9._~-]+$`)
	})
	networkAcquisitionUuidPattern = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	})
)

// Top-level domains that name no public site.
var networkAcquisitionPrivateTlds = map[string]bool{
	"local":       true,
	"localhost":   true,
	"localdomain": true,
	"internal":    true,
	"intranet":    true,
	"lan":         true,
	"home":        true,
	"corp":        true,
	"private":     true,
	"arpa":        true,
	"onion":       true,
}

// ur.io's own hosts, which are no referrer.
var networkAcquisitionOwnHosts = []string{"ur.io"}

// The utm_* names, in the order Encode writes them.
var networkAcquisitionUtmNames = []string{"utm_source", "utm_medium", "utm_campaign", "utm_content", "utm_term"}

// The acquisition of a sign-up: "" for each field it does not know.
type NetworkAcquisition struct {
	Channel      string `json:"channel,omitempty"`
	UtmSource    string `json:"utm_source,omitempty"`
	UtmMedium    string `json:"utm_medium,omitempty"`
	UtmCampaign  string `json:"utm_campaign,omitempty"`
	UtmContent   string `json:"utm_content,omitempty"`
	UtmTerm      string `json:"utm_term,omitempty"`
	ReferrerHost string `json:"referrer_host,omitempty"`
	LandingPath  string `json:"landing_path,omitempty"`
}

// The acquisition a Play install referrer carries, channel "play": its
// utm_* values, read from the referrer as a query (Play's own form,
// "utm_source=google-play&utm_medium=organic"), or from the query of a
// https://ur.io link (a referral invitation's
// https://ur.io/c?bonus=<code>&utm_source=urio&..., which ur.io's Play links
// carry). A referrer left encoded once, as some Play versions return it, is
// read the same. Nothing else in it is read: not the referral code, which
// the app reads itself, and never a click id. nil for an empty referrer.
func ParsePlayInstallReferrer(referrer string) *NetworkAcquisition {
	text := strings.TrimSpace(referrer)
	if text == "" {
		return nil
	}
	lower := strings.ToLower(text)
	leftEncoded := strings.HasPrefix(lower, "https%3a") || strings.HasPrefix(lower, "http%3a") ||
		(!strings.Contains(text, "=") && strings.Contains(lower, "%3d"))
	if leftEncoded {
		if unescaped, err := url.QueryUnescape(text); err == nil {
			text = unescaped
			lower = strings.ToLower(text)
		}
	}
	query := text
	if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") {
		query = ""
		if link, err := url.Parse(text); err == nil && link.Scheme == "https" && strings.EqualFold(link.Hostname(), "ur.io") {
			query = link.RawQuery
		}
	}
	// a malformed pair leaves the pairs before it
	values, _ := url.ParseQuery(query)
	acquisition := &NetworkAcquisition{
		Channel:     NetworkAcquisitionChannelPlay,
		UtmSource:   values.Get("utm_source"),
		UtmMedium:   values.Get("utm_medium"),
		UtmCampaign: values.Get("utm_campaign"),
		UtmContent:  values.Get("utm_content"),
		UtmTerm:     values.Get("utm_term"),
	}
	return normalizeNetworkAcquisition(acquisition)
}

// The acquisition as one string for an app to keep until its sign-up, its
// fields normalized as a query; "" when nothing is left.
// DecodeNetworkAcquisition reads it back.
func (self *NetworkAcquisition) Encode() string {
	acquisition := normalizeNetworkAcquisition(self)
	if acquisition == nil {
		return ""
	}
	values := url.Values{}
	set := func(name string, value string) {
		if value != "" {
			values.Set(name, value)
		}
	}
	set("channel", acquisition.Channel)
	for i, value := range acquisition.utmValues() {
		set(networkAcquisitionUtmNames[i], value)
	}
	set("referrer_host", acquisition.ReferrerHost)
	set("landing_path", acquisition.LandingPath)
	return values.Encode()
}

// The acquisition Encode kept, read back through the allowlist; nil for an
// empty or malformed value, or when nothing allowlisted is left.
func DecodeNetworkAcquisition(encoded string) *NetworkAcquisition {
	values, err := url.ParseQuery(encoded)
	if err != nil {
		return nil
	}
	return normalizeNetworkAcquisition(&NetworkAcquisition{
		Channel:      values.Get("channel"),
		UtmSource:    values.Get("utm_source"),
		UtmMedium:    values.Get("utm_medium"),
		UtmCampaign:  values.Get("utm_campaign"),
		UtmContent:   values.Get("utm_content"),
		UtmTerm:      values.Get("utm_term"),
		ReferrerHost: values.Get("referrer_host"),
		LandingPath:  values.Get("landing_path"),
	})
}

func (self *NetworkAcquisition) utmValues() []string {
	return []string{self.UtmSource, self.UtmMedium, self.UtmCampaign, self.UtmContent, self.UtmTerm}
}

// A copy of the acquisition with each field normalized; nil for none, or when
// nothing allowlisted is left.
func normalizeNetworkAcquisition(acquisition *NetworkAcquisition) *NetworkAcquisition {
	if acquisition == nil {
		return nil
	}
	normalized := &NetworkAcquisition{
		Channel:      normalizeNetworkAcquisitionChannel(acquisition.Channel),
		UtmSource:    normalizeNetworkAcquisitionValue(acquisition.UtmSource),
		UtmMedium:    normalizeNetworkAcquisitionValue(acquisition.UtmMedium),
		UtmCampaign:  normalizeNetworkAcquisitionValue(acquisition.UtmCampaign),
		UtmContent:   normalizeNetworkAcquisitionValue(acquisition.UtmContent),
		UtmTerm:      normalizeNetworkAcquisitionValue(acquisition.UtmTerm),
		ReferrerHost: normalizeNetworkAcquisitionReferrerHost(acquisition.ReferrerHost),
		LandingPath:  normalizeNetworkAcquisitionLandingPath(acquisition.LandingPath),
	}
	if *normalized == (NetworkAcquisition{}) {
		return nil
	}
	return normalized
}

// A channel the format names, lowercase; "" for any other.
func normalizeNetworkAcquisitionChannel(channel string) string {
	switch normalized := strings.ToLower(strings.TrimSpace(channel)); normalized {
	case NetworkAcquisitionChannelWeb, NetworkAcquisitionChannelPlay:
		return normalized
	default:
		return ""
	}
}

// Whether a value or a path segment reads as an id or a token: a UUID, or a
// run of 16 or more letters and digits with a digit among them.
func networkAcquisitionLooksLikeId(text string) bool {
	if networkAcquisitionUuidPattern().MatchString(text) {
		return true
	}
	runs := strings.FieldsFunc(text, func(r rune) bool {
		return r == '.' || r == '_' || r == '~' || r == '-'
	})
	for _, run := range runs {
		if networkAcquisitionIdRunLength <= len(run) && strings.ContainsAny(run, "0123456789") {
			return true
		}
	}
	return false
}

// A utm_* value: lowercase, whitespace as "_", 1 to 64 characters of
// [a-z0-9._-] that do not read as an id; "" otherwise.
func normalizeNetworkAcquisitionValue(value string) string {
	text := strings.Join(strings.FieldsFunc(strings.ToLower(value), unicode.IsSpace), "_")
	if !networkAcquisitionValuePattern().MatchString(text) || networkAcquisitionLooksLikeId(text) {
		return ""
	}
	return text
}

// A referrer host: a bare public host, lowercase, without a leading "www.";
// "" for anything else.
func normalizeNetworkAcquisitionReferrerHost(host string) string {
	text := strings.ToLower(strings.TrimSpace(host))
	text = strings.TrimSuffix(text, ".")
	text = strings.TrimPrefix(text, "www.")
	if text == "" || networkAcquisitionHostMaxLength < len(text) || !networkAcquisitionHostPattern().MatchString(text) {
		return ""
	}
	labels := strings.Split(text, ".")
	if len(labels) < 2 {
		return ""
	}
	for _, label := range labels {
		if !networkAcquisitionHostLabelPattern().MatchString(label) {
			return ""
		}
	}
	// a top-level domain of digits is an IPv4 address
	tld := labels[len(labels)-1]
	if !strings.ContainsFunc(tld, func(r rune) bool { return 'a' <= r && r <= 'z' }) || networkAcquisitionPrivateTlds[tld] {
		return ""
	}
	for _, own := range networkAcquisitionOwnHosts {
		if text == own || strings.HasSuffix(text, "."+own) {
			return ""
		}
	}
	return text
}

// A landing path: lowercase, without its query or fragment, at most 4
// segments of [a-z0-9._~-] and 128 characters, ending before the first
// segment outside that set, a segment that reads as an id as "-"; "" for a
// value that is not a path.
func normalizeNetworkAcquisitionLandingPath(pathname string) string {
	path := pathname
	if i := strings.IndexAny(path, "?#"); 0 <= i {
		path = path[:i]
	}
	path = strings.ToLower(path)
	if !strings.HasPrefix(path, "/") {
		return ""
	}
	segments := []string{}
	for _, segment := range strings.Split(path, "/") {
		if segment == "" {
			continue
		}
		if networkAcquisitionPathMaxSegments <= len(segments) {
			break
		}
		if segment == "." || segment == ".." || !networkAcquisitionPathSegmentPattern().MatchString(segment) {
			break
		}
		kept := segment
		if networkAcquisitionLooksLikeId(segment) {
			kept = "-"
		}
		if networkAcquisitionPathMaxLength < len("/"+strings.Join(append(slices.Clone(segments), kept), "/")) {
			break
		}
		segments = append(segments, kept)
	}
	return "/" + strings.Join(segments, "/")
}

// A network create's args with their acquisition normalized, in a copy so the
// caller's args are not changed; a create with nothing allowlisted sends no
// acquisition.
func networkCreateArgsWithNormalAcquisition(args *NetworkCreateArgs) *NetworkCreateArgs {
	if args == nil || args.Acquisition == nil {
		return args
	}
	normalized := *args
	normalized.Acquisition = normalizeNetworkAcquisition(args.Acquisition)
	return &normalized
}
