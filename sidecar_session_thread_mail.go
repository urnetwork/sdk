//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_session_thread_mail.go -- the message that an agent read, for the card of its mail_read (DESIGN-UI.md
// Q-UI-147).
//
//   - What the card shows is what the mail tool returned, never what the model asked with or wrote. While the run is
//     followed it comes with the result's details. A run's record keeps the message's id and no sender or subject, so for
//     a row read from the record they are looked up in the person's own mailbox.
//   - A call that failed, as one of an agent without the right to the mailbox, has no message in its result, so its row
//     has no card. Nor has one whose message was erased since, or is in a mailbox this person can't read.
//   - What was withheld from the agent of a sign-in mail is withheld in the card too.

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"sync"

	"github.com/urnetwork/sidecar"
)

const (
	// the core's tool that reads one message, by its own name or as ur's command
	sidecarThreadMailTool = "mail_read"
	// the messages one ask looks up. What else is shown is asked for after it
	sidecarThreadMailAskCount = 32
	// the messages kept, more than a window has rows
	sidecarThreadMailKeptCount = 1024
)

// What a thread's source has too where the person's mailbox can be read.
type sidecarThreadMailSource interface {
	// The messages that can be shown, by what names them, and those that did not answer, which may be asked for again.
	mails(ctx context.Context, refs []sidecarThreadMailRef) (refMails map[sidecarThreadMailRef]*SidecarThreadMail, unanswered []sidecarThreadMailRef)
}

// The message a call read, as its result names it. Empty for a row that read none.
type sidecarThreadMailRef struct {
	// the repo it is in, in hex
	repoId    string
	messageId string
	// the agent was given no code or link of it
	signInWithheld bool
}

// What a card shows of a message, from its index entry or the tool's result.
func sidecarThreadMailOf(address string, from string, subject string) *SidecarThreadMail {
	sender := sidecarDeskSenderOf(from)
	name := sender.name
	if name == "" {
		name = sender.address
	}
	return &SidecarThreadMail{
		Address: sidecarThreadWords(address),
		Sender:  sidecarThreadWords(name),
		Subject: sidecarThreadWords(subject),
	}
}

// The messages known of the thread's calls, so that a row read again has its card at once. Safe for concurrent use.
type sidecarThreadMails struct {
	stateLock sync.Mutex
	// nil for one that can't be shown
	refMails map[sidecarThreadMailRef]*SidecarThreadMail
	// those of them that did not answer
	unanswered map[sidecarThreadMailRef]bool
}

func newSidecarThreadMails() *sidecarThreadMails {
	return &sidecarThreadMails{refMails: map[sidecarThreadMailRef]*SidecarThreadMail{}, unanswered: map[sidecarThreadMailRef]bool{}}
}

func (self *sidecarThreadMails) get(ref sidecarThreadMailRef) (mail *SidecarThreadMail, known bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	mail, known = self.refMails[ref]
	return mail, known
}

func (self *sidecarThreadMails) keep(ref sidecarThreadMailRef, mail *SidecarThreadMail) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if _, known := self.refMails[ref]; !known && sidecarThreadMailKeptCount <= len(self.refMails) {
		// those still shown are looked up again
		clear(self.refMails)
		clear(self.unanswered)
	}
	self.refMails[ref] = mail
	delete(self.unanswered, ref)
}

// Those that did not answer have no card until they are looked up again.
func (self *sidecarThreadMails) keepUnanswered(refs []sidecarThreadMailRef) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	for _, ref := range refs {
		if mail, known := self.refMails[ref]; known && mail == nil {
			self.unanswered[ref] = true
		}
	}
}

func (self *sidecarThreadMails) hasUnanswered() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return len(self.unanswered) != 0
}

// Those that did not answer are looked up again.
func (self *sidecarThreadMails) forgetUnanswered() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	for ref := range self.unanswered {
		delete(self.refMails, ref)
	}
	clear(self.unanswered)
}

// Those that couldn't be shown are looked up again.
func (self *sidecarThreadMails) forgetMissing() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	for ref, mail := range self.refMails {
		if mail == nil {
			delete(self.refMails, ref)
		}
	}
	clear(self.unanswered)
}

func (self *sidecarThreadMails) forget() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	clear(self.refMails)
	clear(self.unanswered)
}

// Sets the message that a finished call read, by the names the harness gave the tool, before any cleaning.
func (self *sidecarThreadMails) setMail(row *SidecarThreadRow, toolName string, commandTool string, details json.RawMessage) {
	if toolName == sidecarThreadCommandTool {
		toolName = commandTool
	}
	if toolName != sidecarThreadMailTool || row.Tool.State != SidecarThreadToolDone || len(details) == 0 {
		return
	}
	value := struct {
		MailReference struct {
			RepoId         string   `json:"repo_id"`
			MessageIds     []string `json:"message_ids"`
			SignInWithheld bool     `json:"sign_in_withheld"`
		} `json:"mail_reference"`
		Messages []*struct {
			Id      string `json:"id"`
			Address string `json:"address"`
			From    string `json:"from"`
			Subject string `json:"subject"`
		} `json:"messages"`
	}{}
	if !sidecarThreadDecode(details, &value) || len(value.MailReference.MessageIds) != 1 || value.MailReference.RepoId == "" {
		return
	}
	row.mail = sidecarThreadMailRef{
		repoId:         value.MailReference.RepoId,
		messageId:      value.MailReference.MessageIds[0],
		signInWithheld: value.MailReference.SignInWithheld,
	}
	if len(value.Messages) == 1 {
		if message := value.Messages[0]; message != nil && message.Id == row.mail.messageId {
			self.keep(row.mail, sidecarThreadMailOf(message.Address, message.From, message.Subject))
		}
	}
	row.Tool.Mail, _ = self.get(row.mail)
}

// Puts the messages known on the rows shown, and looks up those that aren't, the newest first. On the view's goroutine.
func (self *SidecarSessionThreadViewController) showMails() {
	source, ok := self.source.(sidecarThreadMailSource)
	mails := self.live.mails
	var rows []*SidecarThreadRow
	var refs []sidecarThreadMailRef
	asked := map[sidecarThreadMailRef]bool{}
	shown := self.list.window().rows
	for i := len(shown) - 1; 0 <= i; i -= 1 {
		held := shown[i]
		if held.mail == (sidecarThreadMailRef{}) || held.Tool == nil || held.Tool.Mail != nil {
			continue
		}
		mail, known := mails.get(held.mail)
		switch {
		case mail != nil:
			rows = append(rows, held.withTool(func(tool *SidecarThreadToolView) { tool.Mail = mail }))
		case !known && !asked[held.mail] && len(refs) < sidecarThreadMailAskCount:
			asked[held.mail] = true
			refs = append(refs, held.mail)
		}
	}
	if 0 < len(rows) {
		self.list.put(rows...)
	}
	if !ok || len(refs) == 0 || self.mailAsks.asking() {
		return
	}
	type answer struct {
		refMails   map[sidecarThreadMailRef]*SidecarThreadMail
		unanswered []sidecarThreadMailRef
	}
	sidecarViewAsk(self.sidecarView, &self.mailAsks, func(ctx context.Context) (answer, error) {
		refMails, unanswered := source.mails(ctx, refs)
		return answer{refMails: refMails, unanswered: unanswered}, nil
	}, func(read answer, err error) {
		for _, ref := range refs {
			mails.keep(ref, read.refMails[ref])
		}
		mails.keepUnanswered(read.unanswered)
		switch {
		case len(read.unanswered) != 0:
			sidecarViewAskAfterFailure(self.sidecarView, &self.mailAgain, func() {
				mails.forgetUnanswered()
				self.showMails()
			})
		case !mails.hasUnanswered():
			self.mailAgain.end()
		}
		self.showMails()
	})
}

// See sidecarThreadMailSource: from the mailbox of the person, by its index.
func (self *sidecarHarnessThreadSource) mails(ctx context.Context, refs []sidecarThreadMailRef) (
	refMails map[sidecarThreadMailRef]*SidecarThreadMail, unanswered []sidecarThreadMailRef,
) {
	refMails = map[sidecarThreadMailRef]*SidecarThreadMail{}
	mail, err := (&sidecarMailOwnerSource{owner: self.owner}).mail(ctx)
	var backend sidecarMailReadBackend
	if err == nil {
		backend, err = mail.readBackend()
	}
	if err != nil {
		if sidecarMailMayAnswer(err) {
			unanswered = refs
		}
		return refMails, unanswered
	}
	ctx, cancel := context.WithTimeout(ctx, mail.settings.CallTimeout)
	defer cancel()
	for _, ref := range refs {
		messageRef, err := sidecar.ParseMailMessageRef(ref.messageId)
		if err != nil {
			continue
		}
		head, err := backend.readMessageHead(ctx, messageRef, ref.signInWithheld)
		if err != nil && sidecarMailMayAnswer(err) {
			unanswered = append(unanswered, ref)
		}
		if err != nil || head == nil || hex.EncodeToString(head.RepoId[:]) != ref.repoId {
			// a message of another repo is not the one that was read
			continue
		}
		refMails[ref] = sidecarThreadMailOf(head.Address, head.From, head.Subject)
	}
	return refMails, unanswered
}

// See sidecarThreadMailSource.
func (self *sidecarLinkThreadSource) mails(ctx context.Context, refs []sidecarThreadMailRef) (
	refMails map[sidecarThreadMailRef]*SidecarThreadMail, unanswered []sidecarThreadMailRef,
) {
	if source, ok := self.record.(sidecarThreadMailSource); ok {
		return source.mails(ctx, refs)
	}
	return nil, nil
}
