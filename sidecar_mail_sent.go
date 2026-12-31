//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_sent.go -- a message as it was sent (DESIGN-UI.md B12, Q-UI-21):
// its HTML as plain blocks, which each app draws with its own text styles. No app
// is given the HTML, so none holds a web view, and nothing of a stranger's runs,
// loads or sends anything. The core makes the blocks and the pictures' copies
// (sidecar/mail_sent.go).
//
//   - A block is a heading, a paragraph, an item of a list, preformatted text, a
//     rule or the place of a picture. It runs the way its own first letter does
//     (RightToLeft), whatever the app's language: its text, its mark and its
//     quote's line stand on that side.
//   - A link is asked about before it opens, with its whole address and its host.
//     OtherHost says that its words name another place than it opens. One with a
//     MailTo opens New message (SidecarMailComposeViewController.WriteFromLink).
//   - A picture that came inside the message is read by its number, once its place
//     is in view (ReadPicture). One from the web is a place with its host until the
//     person asks for them (sidecar_mail_sent_web.go).
//   - LeftOut is the one line that says what is missing.

import (
	"context"
	"slices"
	"strings"

	"golang.org/x/text/unicode/bidi"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// The kinds of a block (SidecarMailBlock.Kind). Keep these untyped so gomobile
// exports them on every app platform.
const (
	SidecarMailBlockHeading   = "heading"
	SidecarMailBlockParagraph = "paragraph"
	// an item of a list, with its Number or a dot. A block after it with the same
	// List that is no item is the item's too, without the mark
	SidecarMailBlockItem = "item"
	// its spaces and line breaks stand, in letters of one width
	SidecarMailBlockPre     = "pre"
	SidecarMailBlockRule    = "rule"
	SidecarMailBlockPicture = "picture"
)

// What the page says is missing (SidecarMailMessageSnapshot.LeftOut), in one
// line. Keep these untyped so gomobile exports them on every app platform.
const (
	SidecarMailLeftOutNone = ""
	// this device cannot show the message as it was sent: its text stands for it
	SidecarMailLeftOutText = "text"
	// it goes on past what this device shows
	SidecarMailLeftOutEnd = "end"
	// a form, a drawing, a frame, or a picture that did not come with it
	SidecarMailLeftOutParts = "parts"
)

// Why a picture is not shown (SidecarMailPictureCopy.ErrorId). Keep these untyped
// so gomobile exports them on every app platform.
const (
	// this device does not show it, and never will
	SidecarMailPictureRefused = "picture_refused"
	// it could not be read now
	SidecarMailPictureFailed = "picture_failed"
)

// A message a link asks for, the link's words and not the person's.
type SidecarMailLinkMessage struct {
	To      *StringList `json:"to"`
	Cc      *StringList `json:"cc"`
	Subject string      `json:"subject"`
	Text    string      `json:"text"`
}

// What a message's words or a picture of it open, once the person says so.
type SidecarMailLink struct {
	// its place in the message, what WriteFromLink takes
	Number int `json:"number"`
	// "" for a new message
	Url  string `json:"url"`
	Host string `json:"host"`
	// the link's words name this host, and it is not the one that opens; "" for none
	OtherHost string `json:"other_host"`
	// nil but for a new message
	MailTo *SidecarMailLinkMessage `json:"mail_to"`
}

// A piece of a block's text.
type SidecarMailSpan struct {
	Text   string `json:"text"`
	Bold   bool   `json:"bold"`
	Italic bool   `json:"italic"`
	Strike bool   `json:"strike"`
	Code   bool   `json:"code"`
	// nil for none
	Link *SidecarMailLink `json:"link"`
}

type SidecarMailSpanList struct {
	exportedList[*SidecarMailSpan]
}

func NewSidecarMailSpanList() *SidecarMailSpanList {
	return &SidecarMailSpanList{
		exportedList: *newExportedList[*SidecarMailSpan](),
	}
}

// The place of a picture.
type SidecarMailPicture struct {
	// what ReadPicture takes, beside the message's id
	Number int `json:"number"`
	// the sender's words for it, "" for none
	Text string `json:"text"`
	// the room the message gives it, 0 where it says none
	Width  int `json:"width"`
	Height int `json:"height"`
	// it came inside the message, so ReadPicture gives it. Otherwise it is on the
	// web, at Host, and ReadPicture gives it after LoadPictures
	Inside bool   `json:"inside"`
	Host   string `json:"host"`
}

// One block of a message, in the order it is read.
type SidecarMailBlock struct {
	// a SidecarMailBlock* value
	Kind string `json:"kind"`
	// a heading's, 1 to 6
	Level int `json:"level"`
	// how many quotes and lists it is inside
	Quote int `json:"quote"`
	List  int `json:"list"`
	// an item's in a numbered list, 0 for a dot
	Number int `json:"number"`
	// one with no letters runs as the block before it does
	RightToLeft bool                 `json:"right_to_left"`
	Spans       *SidecarMailSpanList `json:"spans"`
	// a picture's place, and what it opens; nil for none
	Picture *SidecarMailPicture `json:"picture"`
	Link    *SidecarMailLink    `json:"link"`
}

type SidecarMailBlockList struct {
	exportedList[*SidecarMailBlock]
}

func NewSidecarMailBlockList() *SidecarMailBlockList {
	return &SidecarMailBlockList{
		exportedList: *newExportedList[*SidecarMailBlock](),
	}
}

// A picture as this device wrote it anew: an app's decoder reads these bytes, and
// never the sender's. Never logged.
type SidecarMailPictureCopy struct {
	Number int `json:"number"`
	// "image/png" or "image/jpeg"
	Type   string `json:"type"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Data   []byte `json:"data"`
	// a SidecarMailPicture* value, "" for a picture
	ErrorId string `json:"error_id"`
}

type SidecarMailPictureCallback connect.ApiCallback[*SidecarMailPictureCopy]

// A message as it was sent, as a source answers it.
type sidecarDeskSent struct {
	blocks *SidecarMailBlockList
	links  []*SidecarMailLink
	// a SidecarMailLeftOut* value
	leftOut         string
	webPictureCount int
	// what it came with, whether or not it has HTML, and how many those are in all
	files     []*SidecarMailFile
	fileCount int
	// it could not be read, and may be when it is asked for again: the text stands for it until then
	unanswered bool
}

// The core's message as an app draws it: no blocks for one with no HTML.
func sidecarDeskSentOf(message *sidecar.MailSentMessage) *sidecarDeskSent {
	if message == nil {
		return nil
	}
	sent := &sidecarDeskSent{blocks: NewSidecarMailBlockList(), links: make([]*SidecarMailLink, len(message.Links)), fileCount: message.FileCount}
	// a daemon's answer comes as it is: what is not there is left out
	for _, file := range message.Files {
		if file != nil {
			sent.files = append(sent.files, sidecarMailFileOf(file))
		}
	}
	if !message.Html {
		return sent
	}
	switch leftOut := message.LeftOut; {
	case message.Broken:
		sent.leftOut = SidecarMailLeftOutText
	case leftOut == nil:
	case leftOut.End:
		sent.leftOut = SidecarMailLeftOutEnd
	case 0 < leftOut.Forms+leftOut.Embeds+leftOut.Pictures:
		// what a sender hid, a picture too small to see and a link's own kind take
		// nothing from what a person reads
		sent.leftOut = SidecarMailLeftOutParts
	}
	for i, link := range message.Links {
		if link == nil {
			continue
		}
		sent.links[i] = &SidecarMailLink{Number: i + 1, Url: link.Url, Host: link.Host, OtherHost: link.OtherHost}
		if link.MailTo != nil {
			sent.links[i].MailTo = &SidecarMailLinkMessage{
				To: sidecarStringListOf(link.MailTo.To), Cc: sidecarStringListOf(link.MailTo.Cc), Subject: link.MailTo.Subject, Text: link.MailTo.Text,
			}
		}
	}
	rightToLeft := false
	for _, block := range message.Blocks {
		if block == nil {
			continue
		}
		shown := &SidecarMailBlock{
			Kind: block.Kind, Level: block.Level, Quote: block.Quote, List: block.List, Number: block.Number,
			Spans: NewSidecarMailSpanList(), Link: sent.link(block.Link),
		}
		text := strings.Builder{}
		for _, span := range block.Spans {
			if span == nil {
				continue
			}
			text.WriteString(span.Text)
			shown.Spans.Add(&SidecarMailSpan{
				Text: span.Text, Bold: span.Bold, Italic: span.Italic, Strike: span.Strike, Code: span.Code, Link: sent.link(span.Link),
			})
		}
		if side, ok := sidecarMailRightToLeft(text.String()); ok {
			rightToLeft = side
		}
		shown.RightToLeft = rightToLeft
		if 0 < block.Picture && block.Picture <= len(message.Pictures) && message.Pictures[block.Picture-1] != nil {
			picture := message.Pictures[block.Picture-1]
			shown.Picture = &SidecarMailPicture{
				Number: block.Picture, Text: picture.Text, Width: picture.Width, Height: picture.Height, Inside: picture.Inside, Host: picture.Host,
			}
			if !picture.Inside {
				sent.webPictureCount += 1
			}
		}
		sent.blocks.Add(shown)
	}
	return sent
}

// Whether a text runs from the right: its first letter says so, and one with none
// does not say.
func sidecarMailRightToLeft(text string) (rightToLeft bool, ok bool) {
	for _, r := range text {
		properties, _ := bidi.LookupRune(r)
		switch properties.Class() {
		case bidi.L:
			return false, true
		case bidi.R, bidi.AL:
			return true, true
		}
	}
	return false, false
}

// A link by its number, nil for none there.
func (self *sidecarDeskSent) link(number int) *SidecarMailLink {
	if number <= 0 || len(self.links) < number {
		return nil
	}
	return self.links[number-1]
}

// Whether the message has the place of a picture that came inside it.
func (self *SidecarMailContent) hasPicture(number int) bool {
	return self != nil && slices.ContainsFunc(self.Blocks.getAll(), func(block *SidecarMailBlock) bool {
		return block.Picture != nil && block.Picture.Number == number && block.Picture.Inside
	})
}

// Whether two show the same.
func (self *SidecarMailBlock) equal(block *SidecarMailBlock) bool {
	a, b := *self, *block
	a.Spans, b.Spans, a.Picture, b.Picture, a.Link, b.Link = nil, nil, nil, nil, nil, nil
	if a != b || !self.Link.equal(block.Link) || (self.Picture == nil) != (block.Picture == nil) ||
		self.Picture != nil && *self.Picture != *block.Picture || self.Spans.Len() != block.Spans.Len() {
		return false
	}
	for i, span := range self.Spans.getAll() {
		c, d := *span, *block.Spans.Get(i)
		c.Link, d.Link = nil, nil
		if c != d || !span.Link.equal(block.Spans.Get(i).Link) {
			return false
		}
	}
	return true
}

func (self *SidecarMailLink) equal(link *SidecarMailLink) bool {
	if self == nil || link == nil {
		return self == link
	}
	// one message's links do not change, so its place says what it opens
	return self.Number == link.Number && self.Url == link.Url
}

// What reads a message as it was sent, for a source that can. Each call ends when
// its ctx does.
type sidecarMailSentSource interface {
	// no blocks for a message with no HTML; nil for one this device does not hold, or
	// where the ur it asks can not say
	readSent(ctx context.Context, id string) (*sidecarDeskSent, error)
	// a picture that came inside the message
	readSentPicture(ctx context.Context, id string, number int) (*SidecarMailPictureCopy, error)
}
