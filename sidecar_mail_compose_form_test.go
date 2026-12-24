//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func testMailRecipients(entered string, typed string) sidecarMailRecipients {
	recipients := sidecarMailRecipients{typed: typed}
	if entered != "" {
		recipients.entered = strings.Split(entered, " ")
	}
	return recipients
}

func (self sidecarMailRecipients) text() string {
	return strings.Join(self.entered, " ") + "|" + self.typed
}

func TestMailRecipientsAsTheyAreTyped(t *testing.T) {
	for _, vector := range []struct {
		held  string
		texts []string
		want  string
	}{
		{"", []string{"d", "dana"}, "|dana"},
		{"", []string{"dana@x.example,"}, "dana@x.example|"},
		{"", []string{"dana@x.example; al"}, "dana@x.example|al"},
		{"", []string{"dana@x.example\nalex@y.example\n"}, "dana@x.example alex@y.example|"},
		// what was entered stays, once
		{"dana@x.example", []string{"dana@X.example,"}, "dana@x.example|"},
		// a space ends an address and not a name
		{"", []string{"dana@x.example "}, "dana@x.example|"},
		{"", []string{"Dana "}, "|Dana "},
		{"", []string{"Dana Ortiz <dana@x"}, "|Dana Ortiz <dana@x"},
		{"", []string{"Dana Ortiz <dana@x.example>,"}, "dana@x.example|"},
	} {
		recipients := testMailRecipients(vector.held, "")
		for _, text := range vector.texts {
			recipients = recipients.typeText(text)
		}
		if recipients.text() != vector.want {
			t.Errorf("%q after %q is %q, want %q", vector.texts, vector.held, recipients.text(), vector.want)
		}
	}
	held := testMailRecipients("a@x.example", " b@x.example ")
	if entered := held.enter(); strings.Join(held.all(), " ") != "a@x.example b@x.example" || entered.text() != "a@x.example b@x.example|" ||
		entered.without("b@x.example").text() != "a@x.example|" {
		t.Errorf("entered it is %q", entered.text())
	}
	if blank := testMailRecipients("", "   ").enter(); blank.text() != "|" {
		t.Errorf("blanks are %q", blank.text())
	}
}

func TestMailAddressesInALine(t *testing.T) {
	for _, vector := range []struct {
		text string
		want []string
	}{
		{`"Ortiz, Dana" <dana@x.example>, Alex Kim <alex@y.example>; not an address`, []string{"dana@x.example", "alex@y.example", "not an address"}},
		// two addresses a paste put on one line
		{"a@x.example b@y.example", []string{"a@x.example", "b@y.example"}},
		// a quote or a bracket that is never closed hides nothing after it
		{`"Dana, b@y.example`, []string{`"Dana`, "b@y.example"}},
		{"<dana@x.example, b@y.example", []string{"<dana@x.example", "b@y.example"}},
		{" , ;\n", []string{}},
		// a zero width space, a mark that turns text around, a soft hyphen
		{"da\u200b\u202e\u00ad\ufeffna@x.example", []string{"dana@x.example"}},
	} {
		if got := sidecarMailAddressesIn(vector.text); !slices.Equal(got, vector.want) {
			t.Errorf("%q holds %q, want %q", vector.text, got, vector.want)
		}
	}
}

func TestMailAddressesAServerCouldRead(t *testing.T) {
	limits := defaultSidecarMailComposeLimits()
	longest := strings.Repeat("a", limits.AddressMaxByteCount-len("@x.example")) + "@x.example"
	for _, address := range []string{"dana@x.example", "d.o+tag@sub.x.example", "x@y.zz", "Dana@X.Example", longest} {
		if !limits.isAddress(address) {
			t.Errorf("%q is an address", address)
		}
	}
	for _, text := range []string{
		"", "dana", "dana@", "@x.example", "dana@x", "dana@.example", "dana@x.", "da na@x.example", "a@b@x.example",
		"<dana@x.example>", "dana@x.example,", "dana@x..example", `"dana"@x.example`, "dana@[192.0.2.1]", "dana\t@x.example", "a" + longest,
	} {
		if limits.isAddress(text) {
			t.Errorf("%q is no address", text)
		}
	}
}

func testMailForm(to string) *sidecarMailForm {
	return &sidecarMailForm{from: testMailSam, to: testMailRecipients(to, "")}
}

func TestMailDraftIsWholeAndWithinItsBounds(t *testing.T) {
	limits := defaultSidecarMailComposeLimits()
	form := testMailForm("someone@plain.example")
	form.cc.typed = "c@x.example"
	form.bcc = testMailRecipients("b@x.example", "")
	form.subject, form.text = "s", "t"
	want := &sidecarDeskDraft{
		from: testMailSam, to: []string{"someone@plain.example"}, cc: []string{"c@x.example"}, bcc: []string{"b@x.example"}, subject: "s", text: "t",
	}
	if draft := form.draft(limits); !want.equal(draft) {
		t.Errorf("the draft is %+v", draft)
	}
	many := []string{}
	for i := range limits.RecipientMaxCount {
		many = append(many, fmt.Sprintf("a%d@x.example", i+1))
	}
	for name, vector := range map[string]struct {
		change func(form *sidecarMailForm)
		count  int
	}{
		"no from":         {func(form *sidecarMailForm) { form.from = "" }, 0},
		"nobody":          {func(form *sidecarMailForm) { form.to = sidecarMailRecipients{} }, 0},
		"a bad one":       {func(form *sidecarMailForm) { form.bcc = testMailRecipients("wrong", "") }, 0},
		"a bad one typed": {func(form *sidecarMailForm) { form.cc.typed = "wrong" }, 0},
		"the most":        {func(form *sidecarMailForm) { form.to.entered = many }, limits.RecipientMaxCount},
		"one more":        {func(form *sidecarMailForm) { form.to.entered = many; form.cc.typed = "one@more.example" }, 0},
		// the same address again is the one it is
		"one twice": {func(form *sidecarMailForm) { form.to.entered = many; form.cc.typed = "a1@X.example" }, limits.RecipientMaxCount},
	} {
		form := testMailForm("someone@plain.example")
		vector.change(form)
		if draft := form.draft(limits); (draft != nil) != (0 < vector.count) || draft != nil && len(draft.to) != vector.count {
			t.Errorf("%s: the draft is %+v", name, draft)
		}
	}
}

// An answer names the message it answers and the thread before it, as a mail
// program finds a thread: by the first id.
func TestMailAnswerKeepsItsThread(t *testing.T) {
	limits := defaultSidecarMailComposeLimits()
	long := []string{}
	for i := range 30 {
		long = append(long, fmt.Sprintf("%d@x.example", i))
	}
	for name, vector := range map[string]struct {
		headers    []*SidecarMailHeader
		inReplyTo  string
		references []string
	}{
		"the first answer": {[]*SidecarMailHeader{{Name: "Message-ID", Value: "<a@x.example>"}}, "a@x.example", nil},
		"a later one": {[]*SidecarMailHeader{
			{Name: "Message-ID", Value: "<c@x.example>"}, {Name: "In-Reply-To", Value: "<b@x.example>"}, {Name: "References", Value: "<a@x.example>\t<b@x.example> <a@x.example>"},
		}, "c@x.example", []string{"a@x.example", "b@x.example"}},
		"by In-Reply-To alone": {[]*SidecarMailHeader{
			{Name: "Message-ID", Value: "<c@x.example>"}, {Name: "In-Reply-To", Value: "Your message <b@x.example>"},
		}, "c@x.example", []string{"b@x.example"}},
		"by more than one": {[]*SidecarMailHeader{
			{Name: "Message-ID", Value: "<c@x.example>"}, {Name: "In-Reply-To", Value: "<a@x.example> <b@x.example>"},
		}, "c@x.example", nil},
		"no id": {[]*SidecarMailHeader{{Name: "References", Value: "<a@x.example>"}}, "", nil},
		"no id to name": {[]*SidecarMailHeader{
			{Name: "Message-ID", Value: "<a b@x.example> <noplace> <" + strings.Repeat("a", 256) + "@x.example> <\u202ea@x.example> <\u00e9@x.example> <a@x.example"},
		}, "", nil},
		"a long one": {[]*SidecarMailHeader{
			{Name: "Message-ID", Value: "<z@x.example>"}, {Name: "References", Value: "<" + strings.Join(long, "> <") + "> <z@x.example>"},
		}, "z@x.example", append([]string{long[0]}, long[11:]...)},
	} {
		message := &sidecarDeskMessage{mail: &sidecarDeskMail{from: "dana@x.example", subject: "Re: Lease\n2"}, replyFrom: testMailSam, text: "Hi", headers: vector.headers}
		draft := limits.replyForm(message, "Dana wrote:").draft(limits)
		if draft == nil || draft.inReplyTo != vector.inReplyTo || !slices.Equal(draft.references, vector.references) {
			t.Errorf("%s: it is %+v", name, draft)
		}
		if limits.ReferenceMaxCount < len(draft.references) {
			t.Errorf("%s: it names %d", name, len(draft.references))
		}
		// what whoever approves it reads of the conversation, where it goes into one
		if (draft.replySubject == "Re: Lease 2") != (vector.inReplyTo != "") || strings.ContainsAny(draft.replySubject, "\r\n") {
			t.Errorf("%s: it answers %q", name, draft.replySubject)
		}
		if forward := limits.forwardForm(message, "Forwarded"); forward.inReplyTo != "" || forward.references != nil || forward.replySubject != "" {
			t.Errorf("%s: sent on it is in the thread", name)
		}
	}
}

func TestMailFormHoldsWhatThePersonWrote(t *testing.T) {
	start := testMailForm("someone@plain.example")
	start.from = ""
	for name, vector := range map[string]struct {
		change  func(form *sidecarMailForm)
		written bool
	}{
		// an address to write from is no content
		"from":    {func(form *sidecarMailForm) { form.from = testMailSam }, false},
		"subject": {func(form *sidecarMailForm) { form.subject = "s" }, true},
		"text":    {func(form *sidecarMailForm) { form.text = " " }, true},
		// typing it again changes nothing
		"typed again": {func(form *sidecarMailForm) { form.to = testMailRecipients("", "someone@plain.example") }, false},
		"typed":       {func(form *sidecarMailForm) { form.cc.typed = "c" }, true},
	} {
		form := *start
		vector.change(&form)
		if form.writtenSince(start) != vector.written {
			t.Errorf("%s: written is %t", name, !vector.written)
		}
	}
}

func TestMailSubjectIsOneLineWithinTheCoresBound(t *testing.T) {
	limits := defaultSidecarMailComposeLimits()
	if subject := limits.subject("a\nb\tc"); subject != "a b c" {
		t.Errorf("it is %q", subject)
	}
	for _, vector := range []struct {
		text      string
		byteCount int
	}{
		{strings.Repeat("x", 600), 512}, {strings.Repeat("é", 600), 512},
		// a letter of four bytes is never cut in half
		{"x" + strings.Repeat("😀", 300), 509},
	} {
		if subject := limits.subject(vector.text); len(subject) != vector.byteCount || !utf8.ValidString(subject) {
			t.Errorf("%.8q is cut to %d bytes", vector.text, len(subject))
		}
	}
	if cut, more := sidecarMailCutCount("1234😀6", 5); cut != "1234😀" || !more {
		t.Errorf("it is cut to %q", cut)
	}
	if cut, more := sidecarMailCutCount("éé", 2); cut != "éé" || more {
		t.Errorf("it is cut to %q", cut)
	}
}

func TestMailGoesOutFromThePersonsAddressesAndGroups(t *testing.T) {
	book := func(role string, unavailable ...string) *sidecarDeskBook {
		book := &sidecarDeskBook{
			addresses: []*sidecarDeskAddress{
				{address: testMailAdmin, kind: sidecarDeskKindAdmin, known: true},
				{address: "bot@net.example", kind: sidecarDeskKindAgent, known: true, mine: true},
				{address: testMailSam, kind: sidecarDeskKindId, known: true, mine: true},
				{address: "dana@net.example", kind: sidecarDeskKindId, known: true},
			},
			groups: []*sidecarDeskGroup{
				{address: testMailFamily, members: []*sidecarDeskMember{{memberId: "1", me: true}}},
				{address: "others@net.example", manages: true, members: []*sidecarDeskMember{{memberId: "2"}}},
			},
			people:      []*sidecarDeskPerson{{memberId: "1", role: role, me: true}},
			unavailable: map[string]string{},
		}
		for _, part := range unavailable {
			book.unavailable[part] = "MAIL_UNAVAILABLE"
		}
		return book
	}
	for _, vector := range []struct {
		book *sidecarDeskBook
		want []string
	}{
		{book("owner"), []string{testMailSam, testMailFamily, testMailAdmin}},
		{book("member"), []string{testMailSam, testMailFamily}},
		{book("owner", sidecarDeskPartGroups), []string{testMailSam, testMailAdmin}},
		// whose each address is comes from the people
		{book("owner", sidecarDeskPartPeople), nil},
		{book("owner", sidecarDeskPartAddresses), nil},
		{nil, nil},
	} {
		if froms := vector.book.froms(); !slices.Equal(froms, vector.want) {
			t.Errorf("they are %q, want %q", froms, vector.want)
		}
	}
	two := []string{"receipts@net.example", testMailSam}
	for _, vector := range []struct {
		froms []string
		asked string
		last  string
		want  string
	}{
		{two, testMailSam, "receipts@net.example", testMailSam},
		{two[1:], "other@net.example", "", testMailSam},
		{two, "", "receipts@net.example", "receipts@net.example"},
		// with several and nothing to go by the person says
		{two, "", "", ""},
		{two, "gone@net.example", "gone@net.example", ""},
		{nil, "", "", ""},
	} {
		if from := sidecarMailFromOf(vector.froms, vector.asked, vector.last); from != vector.want {
			t.Errorf("%+v fills in %q", vector, from)
		}
	}
}

func testMailAnswered(from string, subject string, text string, headers ...*SidecarMailHeader) *sidecarDeskMessage {
	return &sidecarDeskMessage{
		mail: &sidecarDeskMail{address: testMailSam, timeMillis: 7, from: from, subject: subject}, headers: headers, text: text, replyFrom: testMailSam,
	}
}

func TestMailAnswerIsFilledIn(t *testing.T) {
	limits := defaultSidecarMailComposeLimits()
	const dana = "Dana Ortiz <dana@sender.example>"
	from := &SidecarMailHeader{Name: "From", Value: dana}
	form := limits.replyForm(testMailAnswered(dana, "Saturday plans", "Still on?\n\n> earlier", from), "Dana wrote:")
	if form.from != testMailSam || form.to.text() != "dana@sender.example|" || form.cc.text() != "|" || form.subject != "Re: Saturday plans" ||
		form.text != "\n\nDana wrote:\n> Still on?\n>\n>> earlier" {
		t.Errorf("it is %+v", form)
	}
	sent := testMailAnswered(testMailSam, "", "", &SidecarMailHeader{Name: "From", Value: testMailSam},
		&SidecarMailHeader{Name: "To", Value: "Alex <alex@y.example>, z@y.example"})
	sent.mail.sent = true
	for _, vector := range []struct {
		message *sidecarDeskMessage
		to      string
	}{
		// a reply address of the sender's own wins
		{testMailAnswered(dana, "", "", from, &SidecarMailHeader{Name: "reply-to", Value: "Lists <lists@sender.example>, dana@sender.example"}),
			"lists@sender.example dana@sender.example|"},
		// with no header read, who the list says it is from
		{testMailAnswered(dana, "", ""), "dana@sender.example|"},
		{testMailAnswered("<>", "", ""), "|"},
		// an answer to what the person sent goes to whom they sent it
		{sent, "alex@y.example z@y.example|"},
	} {
		if to := limits.replyForm(vector.message, "").to.text(); to != vector.to {
			t.Errorf("it goes to %q, want %q", to, vector.to)
		}
	}
	for _, vector := range [][3]string{
		{"RE: plans", "RE: plans", "Fwd: RE: plans"}, {"", "Re:", "Fwd:"}, {"Re: plans", "Re: plans", "Fwd: Re: plans"},
		{"pl\u202eans", "Re: plans", "Fwd: plans"},
	} {
		message := testMailAnswered(dana, vector[0], "")
		if reply, forward := limits.replyForm(message, "").subject, limits.forwardForm(message, "").subject; reply != vector[1] || forward != vector[2] {
			t.Errorf("%q is %q and %q", vector[0], reply, forward)
		}
	}
	// a sender's marks that turn text around are taken out of a quote
	marked := testMailAnswered(dana, "", "safe\u202etext")
	if reply, forward := limits.replyForm(marked, "").text, limits.forwardForm(marked, "").text; !strings.HasSuffix(reply, "> safetext") ||
		!strings.HasSuffix(forward, "\nsafetext") {
		t.Errorf("they are %q and %q", reply, forward)
	}
	limits.QuoteMaxCount = 5
	for _, vector := range [][2]string{{"123456", "\n> 12345\n> …"}, {"12345", "\n> 12345"}, {"1234😀6", "\n> 1234😀\n> …"}} {
		if text := limits.replyForm(testMailAnswered(dana, "", vector[0]), "l").text; text != "\n\nl"+vector[1] {
			t.Errorf("%q is quoted as %q", vector[0], text)
		}
	}
}

func TestMailSentOnNamesWhoItWasFrom(t *testing.T) {
	form := defaultSidecarMailComposeLimits().forwardForm(testMailAnswered("", "Saturday plans", "Still on?",
		&SidecarMailHeader{Name: "To", Value: testMailSam},
		&SidecarMailHeader{Name: "From", Value: "Dana <dana@sender.example>"},
		&SidecarMailHeader{Name: "Date", Value: "Wed, 25 Nov 2026 11:02:00 +0000"},
		&SidecarMailHeader{Name: "Subject", Value: "Saturday plans"},
		&SidecarMailHeader{Name: "Message-ID", Value: "<1@sender.example>"},
	), "Forwarded")
	want := "\n\n---------- Forwarded ----------\nFrom: Dana <dana@sender.example>\nDate: Wed, 25 Nov 2026 11:02:00 +0000\n" +
		"Subject: Saturday plans\nTo: sam@net.example\n\nStill on?"
	if form.from != "" || len(form.recipients()) != 0 || form.subject != "Fwd: Saturday plans" || form.text != want {
		t.Errorf("it is %+v", form)
	}
}

func TestMailSizes(t *testing.T) {
	shown := func(size *SidecarMailSize) string {
		if size.FractionDigitCount == 0 {
			return fmt.Sprintf("%d %s", size.Tenths/10, size.Unit)
		}
		return fmt.Sprintf("%d.%d %s", size.Tenths/10, size.Tenths%10, size.Unit)
	}
	for _, vector := range []struct {
		byteCount int64
		roundUp   bool
		want      string
	}{
		{0, false, "0 byte"}, {1, false, "1 byte"}, {999, false, "999 byte"}, {1_000, false, "1 kilobyte"}, {999_999, false, "999 kilobyte"},
		{1_000_000, false, "1.0 megabyte"}, {1_234_567, false, "1.2 megabyte"}, {5_123_456_789, false, "5.1 gigabyte"}, {-1, true, "0 byte"},
		{999, true, "999 byte"}, {1_001, true, "2 kilobyte"}, {999_001, true, "1.0 megabyte"}, {1_234_567, true, "1.3 megabyte"},
		{700_001, true, "701 kilobyte"}, {614_400, false, "614 kilobyte"}, {1<<63 - 1, true, "9223372036.9 gigabyte"},
	} {
		if got := shown(sidecarMailSizeOf(vector.byteCount, vector.roundUp)); got != vector.want {
			t.Errorf("%d, up %t, reads %q, want %q", vector.byteCount, vector.roundUp, got, vector.want)
		}
	}
	// a message over the cap never reads as if it fit
	units := map[string]int64{SidecarMailSizeByte: 1, SidecarMailSizeKilobyte: 1_000, SidecarMailSizeMegabyte: 1_000_000, SidecarMailSizeGigabyte: 1_000_000_000}
	tenthsOf := func(size *SidecarMailSize) int64 { return size.Tenths * units[size.Unit] }
	for _, cap := range []int64{
		1, 2, 999, 1_000, 1_001, 1_999, 614_400, 999_499, 999_500, 999_999, 1_000_000, 1_048_576, 999_999_999, 1_000_000_000, 5_123_456_789,
	} {
		for _, over := range []int64{1, 2, 99, 999, 1_000, 1_024, 99_999, 100_000, 1_000_000} {
			size, shownCap := tenthsOf(sidecarMailSizeOf(cap+over, true)), tenthsOf(sidecarMailSizeOf(cap, false))
			if size <= shownCap || 10*cap < shownCap || size < 10*(cap+over) {
				t.Errorf("%d over %d reads %d of %d tenths", over, cap, size, shownCap)
			}
		}
	}
}

func TestMailDelays(t *testing.T) {
	for _, vector := range []struct {
		delay       time.Duration
		hourCount   int64
		minuteCount int64
	}{
		{0, 0, 1}, {-5 * time.Millisecond, 0, 1}, {30 * time.Second, 0, 1}, {time.Minute, 0, 1}, {61 * time.Second, 0, 2}, {40 * time.Minute, 0, 40},
		{59 * time.Minute, 0, 59}, {time.Hour, 1, 0}, {61 * time.Minute, 1, 10}, {105 * time.Minute, 1, 50}, {111 * time.Minute, 2, 0},
		{2 * time.Hour, 2, 0}, {140 * time.Minute, 2, 20},
	} {
		if hourCount, minuteCount := sidecarMailDelayOf(vector.delay); hourCount != vector.hourCount || minuteCount != vector.minuteCount {
			t.Errorf("%s reads %d h %d min", vector.delay, hourCount, minuteCount)
		}
	}
	if hourCount, _ := sidecarMailDelayOf(1<<63 - 1); hourCount <= 0 {
		t.Errorf("the longest reads %d h", hourCount)
	}
}
