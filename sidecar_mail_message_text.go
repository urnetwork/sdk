//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_message_text.go -- a message's own words as a screen shows them
// (DESIGN-UI.md B12): its text in parts, with the addresses on the web that may
// be opened from it, its header fields and what is attached. All of it is the
// sender's, so it is untrusted: shown, never run, and nothing of it is fetched.
//
// It is worked out once for each read, off the controller's goroutine.

import (
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/idna"
)

type sidecarMailTextSettings struct {
	// The most characters of an address that opens. 2048: what browsers take.
	// A longer one stays text.
	LinkMaxCharCount int
	// The most addresses of one text that open. 1000: more than a person reads.
	// The rest stay text.
	LinkMaxCount int
	// The text drawn as one. 16 KiB: most messages are one block, and drawing one
	// more takes less than a frame.
	BlockByteCount int
}

func defaultSidecarMailTextSettings() *sidecarMailTextSettings {
	return &sidecarMailTextSettings{
		LinkMaxCharCount: 2048,
		LinkMaxCount:     1000,
		BlockByteCount:   16 * 1024,
	}
}

// A piece of a message's text, in its order. Never logged.
type SidecarMailTextPart struct {
	// the parts with one block are drawn as one text. The next block begins on a
	// line of its own, so a long text can be drawn as it is scrolled to
	Block int    `json:"block"`
	Text  string `json:"text"`
	// for an address on the web: the whole of it, and whose it is in the letters
	// addresses are made of. "" for plain text. Ask before opening it, with both
	Url  string `json:"url"`
	Host string `json:"host"`
}

type SidecarMailTextPartList struct {
	exportedList[*SidecarMailTextPart]
}

func NewSidecarMailTextPartList() *SidecarMailTextPartList {
	return &SidecarMailTextPartList{
		exportedList: *newExportedList[*SidecarMailTextPart](),
	}
}

// A header field, by its own name.
type SidecarMailHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type SidecarMailHeaderList struct {
	exportedList[*SidecarMailHeader]
}

func NewSidecarMailHeaderList() *SidecarMailHeaderList {
	return &SidecarMailHeaderList{
		exportedList: *newExportedList[*SidecarMailHeader](),
	}
}

// The header fields a person can make sense of.
var sidecarMailHeaderNames = []string{"From", "Sender", "Reply-To", "To", "Cc", "Date"}

// The fields a person can read, those with nothing in them left out.
func sidecarMailHeadersOf(headers []*SidecarMailHeader) *SidecarMailHeaderList {
	shown := NewSidecarMailHeaderList()
	for _, header := range headers {
		value := sidecarMailLine(header.Value)
		if value != "" && slices.Contains(sidecarMailHeaderNames, header.Name) {
			shown.Add(&SidecarMailHeader{Name: header.Name, Value: value})
		}
	}
	return shown
}

// An address on the web in a text, by its bytes.
type sidecarMailLink struct {
	start int
	end   int
	host  string
}

// White space and unseen characters end an address.
var sidecarMailLinkPattern = regexp.MustCompile(`(?i)\bhttps?://[^\s\p{Z}\p{C}<>"]+`)

// What ends a sentence rather than the address in it.
const sidecarMailLinkEnds = ".,;:!?'*_"

// The addresses of a text a person can judge before one opens: http or https,
// with a plain host, and with no name before the host, which makes one look like
// another.
func sidecarMailLinksOf(text string, settings *sidecarMailTextSettings) []sidecarMailLink {
	links := []sidecarMailLink{}
	for start := 0; len(links) < settings.LinkMaxCount; {
		found := sidecarMailLinkPattern.FindStringIndex(text[start:])
		if found == nil {
			break
		}
		url := sidecarMailLinkEnd(text[start+found[0] : start+found[1]])
		if utf8.RuneCountInString(url) <= settings.LinkMaxCharCount {
			if host := sidecarMailLinkHost(url); host != "" {
				links = append(links, sidecarMailLink{
					start: start + found[0], end: start + found[0] + len(url), host: host,
				})
			}
		}
		start += found[1]
	}
	return links
}

// An address without the sentence around it: the marks after it, and a bracket
// it did not open.
func sidecarMailLinkEnd(url string) string {
	const opening = "([{"
	const closing = ")]}"
	// how many more of each bracket close than open
	unopened := [len(closing)]int{}
	for i := 0; i < len(url); i += 1 {
		if bracket := strings.IndexByte(opening, url[i]); 0 <= bracket {
			unopened[bracket] -= 1
		} else if bracket := strings.IndexByte(closing, url[i]); 0 <= bracket {
			unopened[bracket] += 1
		}
	}
	for 0 < len(url) {
		last := url[len(url)-1]
		if bracket := strings.IndexByte(closing, last); 0 <= bracket {
			if unopened[bracket] <= 0 {
				return url
			}
			unopened[bracket] -= 1
		} else if strings.IndexByte(sidecarMailLinkEnds, last) < 0 {
			return url
		}
		url = url[:len(url)-1]
	}
	return url
}

// Letters that only look like others become the code they stand for, and a name
// no host can have is refused.
var sidecarMailHostProfile = idna.New(
	idna.MapForLookup(),
	idna.BidiRule(),
	idna.StrictDomainName(true),
	idna.VerifyDNSLength(true),
	// names with two hyphens in third place are in use; sidecarMailLinkHost checks
	// the ends of each label
	idna.CheckHyphens(false),
)

// Whose an address is, "" for one that is not plainly anyone's.
func sidecarMailLinkHost(url string) string {
	_, authority, _ := strings.Cut(url, "://")
	if end := strings.IndexAny(authority, "/?#"); 0 <= end {
		authority = authority[:end]
	}
	if strings.ContainsAny(authority, `@%\`) {
		return ""
	}
	name, port, _ := strings.Cut(authority, ":")
	if name == "" || strings.Trim(port, "0123456789") != "" {
		return ""
	}
	host, err := sidecarMailHostProfile.ToASCII(name)
	if err != nil {
		return ""
	}
	for _, label := range strings.Split(host, ".") {
		if strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return ""
		}
	}
	return strings.ToLower(host)
}

// A text in parts, its links apart, cut into blocks at the ends of its lines.
func sidecarMailTextPartsOf(text string, settings *sidecarMailTextSettings) *SidecarMailTextPartList {
	parts := NewSidecarMailTextPartList()
	text = strings.TrimSpace(sidecarMailText(strings.ReplaceAll(text, "\r\n", "\n")))
	links := sidecarMailLinksOf(text, settings)
	block := 0
	for start := 0; start < len(text); block += 1 {
		end, next := sidecarMailBlockEnd(text, start, links, settings.BlockByteCount)
		for start < end {
			if 0 < len(links) && links[0].start == start {
				link := links[0]
				links = links[1:]
				url := text[link.start:link.end]
				parts.Add(&SidecarMailTextPart{Block: block, Text: url, Url: url, Host: link.host})
				start = link.end
				continue
			}
			plainEnd := end
			if 0 < len(links) {
				plainEnd = min(end, links[0].start)
			}
			parts.Add(&SidecarMailTextPart{Block: block, Text: text[start:plainEnd]})
			start = plainEnd
		}
		start = next
	}
	return parts
}

// Where the block from start ends, and where the next begins: after the last
// line that fits. A line longer than a block is cut at a space, or else between
// two characters, and never in a link.
func sidecarMailBlockEnd(text string, start int, links []sidecarMailLink, blockByteCount int) (end int, next int) {
	if len(text)-start <= blockByteCount {
		return len(text), len(text)
	}
	window := text[start : start+blockByteCount]
	if line := strings.LastIndexByte(window, '\n'); 0 < line {
		return start + line, start + line + 1
	}
	end = start + blockByteCount
	if space := strings.LastIndexByte(window, ' '); 0 < space {
		end = start + space + 1
	}
	for start < end && !utf8.RuneStart(text[end]) {
		end -= 1
	}
	for _, link := range links {
		if end <= link.start {
			break
		}
		if end < link.end {
			end = link.start
			if end == start {
				end = link.end
			}
			break
		}
	}
	if end == start {
		end = start + blockByteCount
	}
	return end, end
}

// What is attached, by the kind a person sorts it by (SidecarMailFile.Kind). Keep
// these untyped so gomobile exports them on every app platform.
const (
	SidecarMailFileImage    = "image"
	SidecarMailFileVideo    = "video"
	SidecarMailFileAudio    = "audio"
	SidecarMailFileDocument = "document"
	SidecarMailFileArchive  = "archive"
	SidecarMailFileOther    = "other"
)

// The kinds in the order they show.
var sidecarMailFileKinds = []string{
	SidecarMailFileImage, SidecarMailFileVideo, SidecarMailFileAudio, SidecarMailFileDocument, SidecarMailFileArchive,
	SidecarMailFileOther,
}

// The kind of a content type, by what the sender says that it is.
func sidecarMailFileKindOf(contentType string) string {
	contentType, _, _ = strings.Cut(strings.ToLower(contentType), ";")
	contentType = strings.TrimSpace(contentType)
	kind, format, _ := strings.Cut(contentType, "/")
	switch kind {
	case "image":
		return SidecarMailFileImage
	case "video":
		return SidecarMailFileVideo
	case "audio":
		return SidecarMailFileAudio
	case "text":
		return SidecarMailFileDocument
	case "application":
		switch format {
		case "pdf", "rtf", "msword", "epub+zip", "json", "xml", "x-ole-storage":
			return SidecarMailFileDocument
		case "ogg":
			return SidecarMailFileAudio
		case "zip", "gzip", "x-gzip", "x-tar", "x-7z-compressed", "x-rar-compressed", "vnd.rar", "x-bzip2", "zstd":
			return SidecarMailFileArchive
		}
		if strings.HasPrefix(format, "vnd.ms-") && format != "vnd.ms-office.macro" || strings.HasPrefix(format, "vnd.openxmlformats-officedocument") ||
			strings.HasPrefix(format, "vnd.oasis.opendocument.") {
			return SidecarMailFileDocument
		}
	}
	return SidecarMailFileOther
}

// One thing attached to a message. Never logged.
type SidecarMailFile struct {
	// its place in the message
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// what ReadFile takes, beside the message's id; 0 where this device can only list
	// the file
	Number int `json:"number"`
	// "" for none given
	Name string `json:"name"`
	Type string `json:"type"`
	// a SidecarMailFile* value
	Kind      string `json:"kind"`
	ByteCount int64  `json:"byte_count"`
	// its format in a few letters, "PDF", "" where it has none to show
	Format string `json:"format"`
	// what its name says it is, where its content is another kind of file: Format is
	// that one's. "" where the two agree
	NameFormat string `json:"name_format"`
	// it is not what its name says, also where NameFormat or Format has no letters
	Disagrees bool `json:"disagrees"`
	// opening it can run code
	Runs    bool `json:"runs"`
	CanSave bool `json:"can_save"`
	CanOpen bool `json:"can_open"`
}

func (self *SidecarMailFile) rowKey() string {
	return self.Key
}

func (self *SidecarMailFile) rowVersion() *int64 {
	return &self.Version
}

type SidecarMailFileList struct {
	exportedList[*SidecarMailFile]
}

func NewSidecarMailFileList() *SidecarMailFileList {
	return &SidecarMailFileList{
		exportedList: *newExportedList[*SidecarMailFile](),
	}
}
