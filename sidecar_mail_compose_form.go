//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_compose_form.go -- a message as a person writes it: its
// addresses, its subject and its text, what an answer and a message sent on start
// as, and the sizes and times its lines name (DESIGN-UI.md B1 and B12). Plain
// functions over values. The core judges what may be sent; what is judged here is
// only what it could not read.
//
// Nothing here is logged.

import (
	"math"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/urnetwork/sidecar"
)

// What a message being written is. Keep these untyped so gomobile exports them
// on every app platform.
const (
	SidecarMailComposeNew     = "new"
	SidecarMailComposeReply   = "reply"
	SidecarMailComposeForward = "forward"
)

// Who a message goes to. Keep these untyped so gomobile exports them on every
// app platform.
const (
	SidecarMailRecipientsTo  = "to"
	SidecarMailRecipientsCc  = "cc"
	SidecarMailRecipientsBcc = "bcc"
)

// What writing a message is held to.
type sidecarMailComposeLimits struct {
	// The most addresses one message names: 100, the core's own bound.
	RecipientMaxCount int
	// The longest address: 254 bytes, the core's own bound.
	AddressMaxByteCount int
	// The most read out of one paste into a field of addresses: 30,000
	// characters, room for every address one message names.
	RecipientTextMaxCount int
	// The longest subject: 512 bytes, the core's own bound.
	SubjectMaxByteCount int
	// The longest text: 200,000 characters, more than anyone types, and as much as
	// a phone's field draws without stalling. The core takes 8 MiB.
	TextMaxCount int
	// The most of the message being answered that is quoted: 20,000 characters.
	QuoteMaxCount int
	// The longest Message-ID an answer names: 256 bytes, the core's own bound.
	MessageIdMaxByteCount int
	// The most ids of a thread it names before the one it answers: 20, the core's
	// own bound.
	ReferenceMaxCount int
	// The most files that go with one message, 50, and the most bytes of them
	// together, 35 MB: the core's own bounds.
	FileMaxCount      int
	FilesMaxByteCount int64
}

func defaultSidecarMailComposeLimits() *sidecarMailComposeLimits {
	return &sidecarMailComposeLimits{
		RecipientMaxCount:     100,
		AddressMaxByteCount:   254,
		RecipientTextMaxCount: 30_000,
		SubjectMaxByteCount:   512,
		TextMaxCount:          200_000,
		QuoteMaxCount:         20_000,
		MessageIdMaxByteCount: 256,
		ReferenceMaxCount:     20,
		FileMaxCount:          50,
		FilesMaxByteCount:     35 * 1000 * 1000,
	}
}

// One of To, Cc and Bcc: the addresses entered, and what is being typed after
// them. Immutable.
type sidecarMailRecipients struct {
	entered []string
	typed   string
}

// What is being typed counts as entered: nobody has to finish it first.
func (self sidecarMailRecipients) all() []string {
	return self.enter().entered
}

// With what is being typed entered.
func (self sidecarMailRecipients) enter() sidecarMailRecipients {
	if self.typed == "" {
		return self
	}
	return sidecarMailRecipients{entered: sidecarMailAddressesJoined(self.entered, sidecarMailAddressesIn(self.typed))}
}

func (self sidecarMailRecipients) without(address string) sidecarMailRecipients {
	return sidecarMailRecipients{
		entered: slices.DeleteFunc(slices.Clone(self.entered), func(held string) bool { return held == address }),
		typed:   self.typed,
	}
}

// What the person has in the field now: the addresses that a comma, a semicolon
// or a new line ended are entered, and so is one that a space follows. The rest
// is still being typed.
func (self sidecarMailRecipients) typeText(text string) sidecarMailRecipients {
	next := self
	rest := text
	if ends := sidecarMailAddressEnds(text); 0 < len(ends) {
		last := ends[len(ends)-1]
		next.entered = sidecarMailAddressesJoined(self.entered, sidecarMailAddressesIn(text[:last]))
		rest = text[last+1:]
	}
	next.typed = strings.TrimLeftFunc(rest, unicode.IsSpace)
	// a space after an address ends it; one inside a name does not
	word := strings.TrimSpace(rest)
	last, _ := utf8.DecodeLastRuneInString(rest)
	if unicode.IsSpace(last) && strings.Contains(word, "@") && !strings.Contains(word, " ") {
		return next.enter()
	}
	return next
}

func (self sidecarMailRecipients) equal(other sidecarMailRecipients) bool {
	return self.typed == other.typed && slices.Equal(self.entered, other.entered)
}

// What the person wrote. Immutable.
type sidecarMailForm struct {
	// "" while none is chosen
	from    string
	to      sidecarMailRecipients
	cc      sidecarMailRecipients
	bcc     sidecarMailRecipients
	subject string
	text    string
	// of an answer: the message it answers and the thread before that, for the
	// mail programs that show a thread together
	inReplyTo  string
	references []string
	// the subject of the message it answers, for whom the person's device asks
	// before it goes
	replySubject string
	// the files that go with it, each kept beside the draft
	files []*sidecar.MailDraftFile
	// the names of those the person chose that were not copied when the screen or
	// the app closed: it does not go out until they took each off, or attached it
	// again
	missing []string
}

func (self *sidecarMailForm) recipients() []string {
	return sidecarMailAddressesJoined(sidecarMailAddressesJoined(self.to.all(), self.cc.all()), self.bcc.all())
}

// The field of a SidecarMailRecipients* value, nil for none.
func (self *sidecarMailForm) field(field string) *sidecarMailRecipients {
	switch field {
	case SidecarMailRecipientsTo:
		return &self.to
	case SidecarMailRecipientsCc:
		return &self.cc
	case SidecarMailRecipientsBcc:
		return &self.bcc
	}
	return nil
}

// With what is being typed entered, in every field.
func (self *sidecarMailForm) enter() *sidecarMailForm {
	next := *self
	next.to, next.cc, next.bcc = self.to.enter(), self.cc.enter(), self.bcc.enter()
	return &next
}

// Whether the person wrote anything into a form that started as start. An
// address to write from is no content.
func (self *sidecarMailForm) writtenSince(start *sidecarMailForm) bool {
	now, then := self.enter(), start.enter()
	return now.subject != then.subject || now.text != then.text || !sidecarMailFilesEqual(now.files, then.files) || !slices.Equal(now.missing, then.missing) ||
		!now.to.equal(then.to) || !now.cc.equal(then.cc) || !now.bcc.equal(then.bcc)
}

// A message as the core is asked to send it.
type sidecarDeskDraft struct {
	from    string
	to      []string
	cc      []string
	bcc     []string
	subject string
	text    string
	// as sidecarMailForm's
	inReplyTo    string
	references   []string
	replySubject string
	// the Outbox's key, by which its files are found
	key   string
	files []*sidecar.MailDraftFile
}

func (self *sidecarDeskDraft) equal(other *sidecarDeskDraft) bool {
	return self != nil && other != nil && self.from == other.from && self.subject == other.subject && self.text == other.text &&
		slices.Equal(self.to, other.to) && slices.Equal(self.cc, other.cc) && slices.Equal(self.bcc, other.bcc) &&
		self.inReplyTo == other.inReplyTo && self.replySubject == other.replySubject && slices.Equal(self.references, other.references) && sidecarMailFilesEqual(self.files, other.files)
}

// The message to ask for, nil while the form is not one that could be sent.
func (self *sidecarMailForm) draft(limits *sidecarMailComposeLimits) *sidecarDeskDraft {
	recipients := self.recipients()
	if self.from == "" || len(recipients) == 0 || limits.RecipientMaxCount < len(recipients) ||
		slices.ContainsFunc(recipients, func(address string) bool { return !limits.isAddress(address) }) {
		return nil
	}
	return &sidecarDeskDraft{
		from: self.from, to: self.to.all(), cc: self.cc.all(), bcc: self.bcc.all(), subject: self.subject, text: self.text,
		inReplyTo: self.inReplyTo, references: self.references, replySubject: self.replySubject, files: self.files,
	}
}

// What ends an address in a line of them.
const sidecarMailAddressEndMarks = ",;\n\r\t"

// What no address holds outside a quoted name, which is not taken here.
const sidecarMailNotInAddress = "<>,;:\"()[]\\"

// Where each mark that ends an address is. A quote or a bracket that is never
// closed hides none of them.
func sidecarMailAddressEnds(text string) []int {
	ends := []int{}
	for i := 0; i < len(text); i += 1 {
		switch mark := text[i]; mark {
		case '"', '<':
			if mark == '<' {
				mark = '>'
			}
			if skip := strings.IndexByte(text[i+1:], mark); 0 <= skip {
				i += 1 + skip
			}
		default:
			if strings.IndexByte(sidecarMailAddressEndMarks, mark) != -1 {
				ends = append(ends, i)
			}
		}
	}
	return ends
}

// The addresses in a line of them, as a person types or pastes one or a
// message's own fields hold it: the names beside them are dropped. Text that is
// no address is kept as it is, so the person sees what is wrong with it.
func sidecarMailAddressesIn(text string) []string {
	found := []string{}
	take := func(part string) {
		line := sidecarMailAddressText(part)
		address := line
		if open := strings.LastIndexByte(line, '<'); 0 <= open {
			if end := strings.IndexByte(line[open:], '>'); 0 < end {
				address = strings.TrimSpace(line[open+1 : open+end])
			}
		}
		words := strings.Fields(address)
		if 1 < len(words) && !slices.ContainsFunc(words, func(word string) bool { return !strings.Contains(word, "@") }) {
			// addresses with nothing but a space between them
			found = append(found, words...)
		} else if address != "" {
			found = append(found, address)
		}
	}
	start := 0
	for _, end := range sidecarMailAddressEnds(text) {
		take(text[start:end])
		start = end + 1
	}
	take(text[start:])
	return found
}

// An address on one line, without the marks nobody sees: one that only looks
// like another is not it.
func sidecarMailAddressText(text string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, sidecarMailLine(text)))
}

// Both, the first of each kept.
func sidecarMailAddressesJoined(held []string, more []string) []string {
	joined := make([]string, 0, len(held)+len(more))
	keys := map[string]bool{}
	for _, address := range slices.Concat(held, more) {
		if key := sidecarMailAddressKey(address); !keys[key] {
			keys[key] = true
			joined = append(joined, address)
		}
	}
	return joined
}

// One spelling for the addresses that a mail server takes as one: a domain has no
// capitals.
func sidecarMailAddressKey(address string) string {
	at := strings.LastIndexByte(address, '@')
	if at < 0 {
		return address
	}
	return address[:at+1] + strings.ToLower(address[at+1:])
}

// The domain of an address as the core names it, "" for none.
func sidecarMailAddressDomain(address string) string {
	return strings.ToLower(address[strings.LastIndexByte(address, '@')+1:])
}

// Whether a mail server could read it as an address. Whether it exists is not
// known before a send.
func (self *sidecarMailComposeLimits) isAddress(text string) bool {
	local, domain, ok := strings.Cut(text, "@")
	labels := strings.Split(domain, ".")
	return ok && local != "" && !strings.Contains(domain, "@") &&
		// a domain no dot is in takes no mail
		1 < len(labels) && !slices.Contains(labels, "") &&
		!strings.ContainsFunc(text, func(r rune) bool {
			return unicode.IsSpace(r) || unicode.IsControl(r) || strings.ContainsRune(sidecarMailNotInAddress, r)
		}) && len(text) <= self.AddressMaxByteCount
}

// A subject as it may be written: one line, within the core's bound.
func (self *sidecarMailComposeLimits) subject(text string) string {
	line := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, text)
	return sidecarMailCutBytes(line, self.SubjectMaxByteCount)
}

// At most byteCount bytes of a text, whole characters.
func sidecarMailCutBytes(text string, byteCount int) string {
	if len(text) <= byteCount {
		return text
	}
	for 0 < byteCount && !utf8.RuneStart(text[byteCount]) {
		byteCount -= 1
	}
	return text[:byteCount]
}

// At most count characters of a text, and whether that is less than all.
func sidecarMailCutCount(text string, count int) (string, bool) {
	if len(text) <= count {
		return text, false
	}
	for i := range text {
		if count == 0 {
			return text[:i], true
		}
		count -= 1
	}
	return text, false
}

// The addresses that a message can go out from: the person's own, the groups
// they are in, and admin@ for Owners and Admins, who alone see it in a team
// (Q-UI-5). Whether this device may send as one is the core's to say, and its
// check says it while the person writes.
func (self *sidecarDeskBook) froms() []string {
	if self == nil || self.notMine() != "" {
		return nil
	}
	froms := []string{}
	for _, address := range self.addresses {
		if address.mine && address.kind == sidecarDeskKindId {
			froms = append(froms, address.address)
		}
	}
	if !self.misses(sidecarDeskPartGroups) {
		for _, group := range self.groups {
			if group.you() {
				froms = append(froms, group.address)
			}
		}
	}
	me := self.me()
	for _, address := range self.addresses {
		if address.kind == sidecarDeskKindAdmin && (address.mine || me != nil && me.administers()) {
			froms = append(froms, address.address)
		}
	}
	return sidecarMailAddressesJoined(froms, nil)
}

// The address to fill in, "" where the person has to say: the one the screen was
// opened for, the only one there is, or the one last written from. Which of
// several is their main one the sources do not say (AN-53).
func sidecarMailFromOf(froms []string, asked string, last string) string {
	for _, from := range froms {
		if asked != "" && strings.EqualFold(from, asked) {
			return from
		}
	}
	switch {
	case len(froms) == 1:
		return froms[0]
	case slices.Contains(froms, last):
		return last
	}
	return ""
}

func (self *sidecarDeskMessage) header(name string) []string {
	values := []string{}
	for _, header := range self.headers {
		if strings.EqualFold(header.Name, name) {
			values = append(values, header.Value)
		}
	}
	return values
}

// What an answer to message starts as. line is the app's own words for who wrote
// it and when, in the person's language.
func (self *sidecarMailComposeLimits) replyForm(message *sidecarDeskMessage, line string) *sidecarMailForm {
	addresses := func(texts ...string) []string {
		found := []string{}
		for _, text := range texts {
			for _, address := range sidecarMailAddressesIn(text) {
				if self.isAddress(address) {
					found = append(found, address)
				}
			}
		}
		return found
	}
	to := []string{}
	if message.mail.sent {
		// an answer to what the person sent goes to whom they sent it
		to = addresses(message.header("To")...)
	} else {
		for _, texts := range [][]string{message.header("Reply-To"), message.header("From"), {message.mail.from}} {
			if to = addresses(texts...); 0 < len(to) {
				break
			}
		}
	}
	quoted := []string{}
	for _, text := range strings.Split(self.quoted(message.text), "\n") {
		switch {
		case strings.HasPrefix(text, ">"):
			quoted = append(quoted, ">"+text)
		case strings.TrimSpace(text) == "":
			quoted = append(quoted, ">")
		default:
			quoted = append(quoted, "> "+text)
		}
	}
	form := &sidecarMailForm{
		from:    message.replyFrom,
		to:      sidecarMailRecipients{entered: sidecarMailAddressesJoined(to, nil)},
		subject: self.markedSubject("Re:", message.mail.subject),
		text:    "\n\n" + line + "\n" + strings.Join(quoted, "\n"),
	}
	if form.inReplyTo, form.references = self.thread(message); form.inReplyTo != "" {
		form.replySubject = self.subject(sidecarMailLine(message.mail.subject))
	}
	return form
}

// What an answer to message names: its Message-ID, and the ids of the thread before
// it, oldest first. Of a longer thread the first stays, by which a thread is found,
// and the last ones. None for a message with no id that a header can name.
func (self *sidecarMailComposeLimits) thread(message *sidecarDeskMessage) (inReplyTo string, references []string) {
	ids := self.messageIds(message.header("Message-ID"))
	if len(ids) == 0 {
		return "", nil
	}
	inReplyTo = ids[0]
	before := self.messageIds(message.header("References"))
	if len(before) == 0 {
		// more than one says nothing of which came first
		if before = self.messageIds(message.header("In-Reply-To")); 1 < len(before) {
			before = nil
		}
	}
	before = slices.DeleteFunc(before, func(id string) bool { return id == inReplyTo })
	if self.ReferenceMaxCount < len(before) {
		before = append(before[:1:1], before[len(before)-self.ReferenceMaxCount+1:]...)
	}
	return inReplyTo, before
}

// The ids header values name in brackets, each once, less those the core would not
// write again: it takes them in ASCII alone.
func (self *sidecarMailComposeLimits) messageIds(values []string) []string {
	ids := []string{}
	for _, value := range values {
		for {
			_, after, ok := strings.Cut(value, "<")
			if !ok {
				break
			}
			id, rest, ok := strings.Cut(after, ">")
			if !ok {
				break
			}
			value = rest
			if len(id) <= self.MessageIdMaxByteCount && strings.Contains(id, "@") && !strings.Contains(id, "<") && !slices.Contains(ids, id) &&
				!strings.ContainsFunc(id, func(character rune) bool { return character <= ' ' || '~' < character }) {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

// What message sent on starts as. The person says to whom, and from which
// address. line is the app's own words for a message sent on.
func (self *sidecarMailComposeLimits) forwardForm(message *sidecarDeskMessage, line string) *sidecarMailForm {
	lines := []string{"---------- " + line + " ----------"}
	// the fields by their own names, which no language changes
	for _, name := range []string{"From", "Date", "Subject", "To", "Cc"} {
		if values := message.header(name); 0 < len(values) {
			lines = append(lines, name+": "+sidecarMailLine(values[0]))
		}
	}
	return &sidecarMailForm{
		subject: self.markedSubject("Fwd:", message.mail.subject),
		text:    "\n\n" + strings.Join(lines, "\n") + "\n\n" + self.quoted(message.text),
	}
}

// What a link asks for, the addresses that are none left out.
func (self *sidecarMailComposeLimits) linkForm(link *SidecarMailLinkMessage) *sidecarMailForm {
	recipientsOf := func(texts *StringList) sidecarMailRecipients {
		return sidecarMailRecipients{entered: sidecarMailAddressesJoined(nil, slices.DeleteFunc(slices.Clone(texts.getAll()), func(address string) bool {
			return !self.isAddress(address)
		}))}
	}
	text, _ := sidecarMailCutCount(sidecarMailText(link.Text), self.TextMaxCount)
	return &sidecarMailForm{to: recipientsOf(link.To), cc: recipientsOf(link.Cc), subject: self.subject(sidecarMailLine(link.Subject)), text: text}
}

// A subject with its mark, which every mail app reads and none translates. One
// that has it keeps it alone.
func (self *sidecarMailComposeLimits) markedSubject(mark string, subject string) string {
	line := sidecarMailLine(subject)
	if len(line) < len(mark) || !strings.EqualFold(line[:len(mark)], mark) {
		line = strings.TrimSpace(mark + " " + line)
	}
	return self.subject(line)
}

// As much of a text as is quoted, with a mark where it goes on.
func (self *sidecarMailComposeLimits) quoted(text string) string {
	text = strings.TrimSpace(sidecarShownText(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text)))
	cut, more := sidecarMailCutCount(text, self.QuoteMaxCount)
	if more {
		return strings.TrimRightFunc(cut, unicode.IsSpace) + "\n…"
	}
	return cut
}

// A unit of size, each a thousand of the one before. Keep these untyped so
// gomobile exports them on every app platform.
const (
	SidecarMailSizeByte     = "byte"
	SidecarMailSizeKilobyte = "kilobyte"
	SidecarMailSizeMegabyte = "megabyte"
	SidecarMailSizeGigabyte = "gigabyte"
)

// A size as a person reads it: bytes and kilobytes whole, megabytes and gigabytes
// to a tenth. The app writes the number and the unit in the person's language.
type SidecarMailSize struct {
	// the number, ten times over
	Tenths int64 `json:"tenths"`
	// how many digits it shows after the point: 0 or 1
	FractionDigitCount int `json:"fraction_digit_count"`
	// a SidecarMailSize* unit
	Unit string `json:"unit"`
}

// What a send uploads, which the core gives in whole MB.
func sidecarMailUploadOf(byteCount int64) *SidecarMailSize {
	size := sidecarMailSizeOf(byteCount, true)
	if size.Tenths%10 == 0 {
		size.FractionDigitCount = 0
	}
	return size
}

// A size in the smallest unit that holds it under a thousand. A message's size
// is rounded up, and the most that a domain takes down, so a message over it
// never reads as if it fit.
func sidecarMailSizeOf(byteCount int64, roundUp bool) *SidecarMailSize {
	byteCount = max(byteCount, 0)
	units := []struct {
		unit     string
		step     int64
		oneSteps int64
	}{
		{SidecarMailSizeByte, 1, 1},
		{SidecarMailSizeKilobyte, 1_000, 1},
		{SidecarMailSizeMegabyte, 100_000, 10},
		{SidecarMailSizeGigabyte, 100_000_000, 10},
	}
	for i, unit := range units {
		steps := byteCount / unit.step
		if roundUp && byteCount%unit.step != 0 {
			steps += 1
		}
		// rounding up past 999 of a unit reads in the next
		if i == len(units)-1 || steps < 1_000*unit.oneSteps {
			size := &SidecarMailSize{Tenths: steps, FractionDigitCount: 1, Unit: unit.unit}
			if unit.oneSteps == 1 {
				size.Tenths, size.FractionDigitCount = 10*steps, 0
			}
			return size
		}
	}
	return nil
}

// A time as a person reads it after "about": minutes, or hours and tens of
// minutes, rounded up, and never less than a minute.
func sidecarMailDelayOf(delay time.Duration) (hourCount int64, minuteCount int64) {
	minuteCount = max(int64(math.Ceil(delay.Minutes())), 1)
	if minuteCount < 60 {
		return 0, minuteCount
	}
	tens := (minuteCount%60 + 9) / 10
	return minuteCount/60 + tens/6, tens % 6 * 10
}
