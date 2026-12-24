//go:build !ios_extension && !js

package sdk

// sidecar_mail_desk_core.go -- where the mail screens' data comes from on this
// Sidecar: its mail (sidecar_mail.go), whose book and inbox answer the same
// from the core in this process and from ur's daemon. Values pass as they are,
// with no JSON between.
//
// The mail component attaches some time after the Sidecar opens, so a read
// waits for it, and what listens hears of it.

import (
	"context"
	"errors"
	"io"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// How long a read waits for the mail to attach before the screen says that it
// has not started: longer than the core takes to open its stores on a phone.
const sidecarMailAttachTimeout = 10 * time.Second

// What the codes of an Unsubscribe's own refusals begin with.
const sidecarMailUnsubscribeCodePrefix = "MAIL_UNSUBSCRIBE_"

// Reads this Sidecar's mail for the member signed in to api, as long as they are
// (sidecar_view_member.go). Safe for concurrent use.
type sidecarMailOwnerSource struct {
	sidecarViewMember
	owner *Sidecar
	api   *Api
}

// The desk of this Sidecar's mail, and its source: the same ones until another
// member is here.
func (self *Sidecar) mailDeskOf(api *Api) (*sidecarMailDesk, *sidecarMailOwnerSource) {
	for {
		held, heldSource := func() (*sidecarMailDesk, *sidecarMailOwnerSource) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			return self.mailDesk, self.mailDeskSource
		}()
		if held != nil && heldSource.api == api && held.checkMember() {
			return held, heldSource
		}
		source := &sidecarMailOwnerSource{sidecarViewMember: newSidecarViewMember(self, api), owner: self, api: api}
		desk := newSidecarMailDesk(self.ctx, source, defaultSidecarMailDeskSettings())
		set := func() bool {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if self.mailDesk != held {
				return false
			}
			self.mailDesk = desk
			self.mailDeskSource = source
			return true
		}()
		if set {
			if held != nil {
				held.Close()
			}
			return desk, source
		}
		// another screen made one meanwhile
		desk.Close()
	}
}

// A list of mail (sidecar_mail_list_view_controller.go) of the member signed in
// to api. Close it with the screen.
func (self *Sidecar) OpenMailListViewController(api *Api) *SidecarMailListViewController {
	desk, source := self.mailDeskOf(api)
	return newSidecarMailListViewController(self.ctx, source, desk, defaultSidecarMailListSettings())
}

// Burner's home (sidecar_burner_home_view_controller.go) for the member signed
// in to api. Close it with the screen.
func (self *Sidecar) OpenBurnerHomeViewController(api *Api) *SidecarBurnerHomeViewController {
	desk, source := self.mailDeskOf(api)
	return newSidecarBurnerHomeViewController(self.ctx, source, desk, defaultSidecarBurnerHomeSettings())
}

// A message (sidecar_mail_message_view_controller.go) of the member signed in to
// api. Close it with the screen.
func (self *Sidecar) OpenMailMessageViewController(api *Api) *SidecarMailMessageViewController {
	desk, source := self.mailDeskOf(api)
	return newSidecarMailMessageViewController(self.ctx, source, desk, defaultSidecarMailMessageSettings())
}

// This Sidecar's mail, waited for while it attaches.
func (self *sidecarMailOwnerSource) mail(ctx context.Context) (*SidecarMail, error) {
	if mail := self.owner.GetMail(); mail != nil {
		return mail, mail.callErr()
	}
	attached := make(chan struct{}, 1)
	sub := self.owner.AddComponentsListener(sidecarMailAttached(func() {
		select {
		case attached <- struct{}{}:
		default:
		}
	}))
	defer sub.Close()
	timeout := time.After(sidecarMailAttachTimeout)
	for {
		// after the listener, so an attachment between is not missed
		if mail := self.owner.GetMail(); mail != nil {
			return mail, mail.callErr()
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timeout:
			return nil, &sidecarReadError{id: SidecarMailErrorNoMail}
		case <-attached:
		}
	}
}

type sidecarMailAttached func()

func (self sidecarMailAttached) OnComponentsChanged() {
	self()
}

// Runs a read with this Sidecar's mail, bounded as the mail's other calls are.
func sidecarMailOwnerRead[T any](
	self *sidecarMailOwnerSource,
	ctx context.Context,
	read func(ctx context.Context, mail *SidecarMail) (T, error),
) (T, error) {
	mail, err := self.mail(ctx)
	if err == nil {
		callCtx, cancel := context.WithTimeout(ctx, mail.settings.CallTimeout)
		defer cancel()
		var answer T
		if answer, err = read(callCtx, mail); err == nil {
			return answer, nil
		}
	}
	var none T
	return none, sidecarMailReadErrorOf(err)
}

// What a screen shows for a read that ended in err.
func sidecarMailReadErrorOf(err error) error {
	var readError *sidecarReadError
	if errors.As(err, &readError) {
		return err
	}
	return sidecarMailReadErrorOfCode(sidecarMailCodeOf(err))
}

func sidecarMailReadErrorOfCode(code string) error {
	readError := &sidecarReadError{id: code}
	switch code {
	case sidecarMailCodeOnReceiver, sidecarMailCodeNoMailbox:
		// another device's mail, and none
		readError.state = SidecarReadUnavailable
	case sidecarMailCodeNotConsented:
		readError.state = SidecarReadNotAllowed
	case sidecarMailCodeHolderOffline:
		readError.offline = true
	}
	return readError
}

// See sidecarMailDeskSource.
func (self *sidecarMailOwnerSource) listen(book func(), inbox func()) Sub {
	hears := &sidecarMailHears{owner: self.owner, book: book, inbox: inbox}
	hears.keep(self.owner.AddComponentsListener(sidecarMailAttached(func() {
		if hears.attach() {
			book()
			inbox()
		}
	})))
	hears.attach()
	return newSub(hears.close)
}

// Listens to a Sidecar's mail from when it attaches.
type sidecarMailHears struct {
	owner *Sidecar
	book  func()
	inbox func()

	stateLock sync.Mutex
	attached  bool
	closed    bool
	subs      []Sub
}

func (self *sidecarMailHears) OnBookChanged() {
	self.book()
}

func (self *sidecarMailHears) OnInboxChanged() {
	self.inbox()
}

// Listens where there is a mail and nothing listens yet: whether it began to.
func (self *sidecarMailHears) attach() bool {
	mail := self.owner.GetMail()
	if mail == nil {
		return false
	}
	first := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		first := !self.attached && !self.closed
		self.attached = true
		return first
	}()
	if !first {
		return false
	}
	self.keep(mail.Book().AddListener(self))
	self.keep(mail.Inbox().AddListener(self))
	return true
}

func (self *sidecarMailHears) keep(sub Sub) {
	closed := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if !self.closed {
			self.subs = append(self.subs, sub)
		}
		return self.closed
	}()
	if closed {
		sub.Close()
	}
}

func (self *sidecarMailHears) close() {
	subs := func() []Sub {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.closed = true
		subs := self.subs
		self.subs = nil
		return subs
	}()
	for _, sub := range subs {
		sub.Close()
	}
}

// See sidecarMailDeskSource.
func (self *sidecarMailOwnerSource) readBook(ctx context.Context) (*sidecarDeskBook, error) {
	return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) (*sidecarDeskBook, error) {
		state, _, err := mail.Book().answered(ctx)
		if err != nil {
			return nil, err
		}
		for _, part := range state.Unavailable {
			if part.Part == sidecarDeskPartBook {
				// the network it was read for changed on the way
				return nil, sidecarMailReadErrorOfCode(part.Code)
			}
		}
		return sidecarDeskBookOf(state), nil
	})
}

// See sidecarMailDeskSource.
func (self *sidecarMailOwnerSource) readUnread(ctx context.Context) (*sidecarDeskUnread, error) {
	return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) (*sidecarDeskUnread, error) {
		state, _, err := mail.Inbox().answered(ctx)
		if err != nil {
			return nil, err
		}
		for _, part := range state.Unavailable {
			return nil, sidecarMailReadErrorOfCode(part.Code)
		}
		unread := &sidecarDeskUnread{
			addresses: map[string]int{}, categories: map[string]int{}, inboxes: state.Inboxes, complete: state.Complete,
		}
		for _, address := range state.Addresses {
			unread.addresses[strings.ToLower(address.Address)] = address.Unread
		}
		for _, burner := range state.Burners {
			unread.categories[burner.Label] = burner.Unread
		}
		return unread, nil
	})
}

// See sidecarMailListSource.
func (self *sidecarMailOwnerSource) readMail(ctx context.Context, request *sidecarDeskMailRequest) (*sidecarDeskMailPage, error) {
	return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) (*sidecarDeskMailPage, error) {
		backend, err := mail.readBackend()
		if err != nil {
			return nil, err
		}
		list := &sidecarMailListRequest{
			Folder: request.folder, Addresses: request.addresses, Cursor: request.cursor, Limit: request.limit,
		}
		if request.category != "" {
			list.BurnerLabels = []string{request.category}
		}
		list.Inboxes = len(list.Addresses) == 0 && len(list.BurnerLabels) == 0 && list.Folder != sidecarDeskFolderAll
		answer, err := backend.listMessages(ctx, list)
		if err != nil {
			return nil, err
		}
		page := &sidecarDeskMailPage{cursor: answer.NextCursor, unreadableCount: answer.Unreadable}
		for _, message := range answer.Messages {
			if message != nil {
				page.mails = append(page.mails, sidecarDeskMailOf(message))
			}
		}
		return page, nil
	})
}

// See sidecarMailDeskSource: a person's act, which the daemon takes confirmed.
func (self *sidecarMailOwnerSource) setFlags(ctx context.Context, id string, flags *sidecarDeskFlags) (int, error) {
	mail, err := self.mail(ctx)
	if err != nil {
		return 0, sidecarMailRefusalOf(err)
	}
	callCtx, cancel := context.WithTimeout(ctx, mail.settings.CallTimeout)
	defer cancel()
	ref, err := sidecar.ParseMailMessageRef(id)
	if err != nil {
		return 0, sidecarMailRefusalOf(err)
	}
	backend, err := mail.readBackend()
	if err != nil {
		return 0, sidecarMailRefusalOf(err)
	}
	result, err := backend.setFlags(callCtx, []sidecar.MailMessageRef{ref}, &sidecar.MailInboxFlags{
		Seen: flags.seen, Flagged: flags.flagged, Trash: flags.trash, Archive: flags.archive, Verdict: flags.verdict,
	})
	if err != nil {
		return 0, sidecarMailRefusalOf(err)
	}
	mail.Inbox().change()
	return result.TeachFailed, nil
}

// See sidecarMailMessageSource.
func (self *sidecarMailOwnerSource) readMessage(ctx context.Context, id string) (*sidecarDeskMessage, error) {
	ref, err := sidecar.ParseMailMessageRef(id)
	if err != nil {
		return nil, nil
	}
	message, err := sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) (*sidecarDeskMessage, error) {
		backend, err := mail.readBackend()
		if err != nil {
			return nil, err
		}
		read, err := backend.readMessage(ctx, ref)
		if err != nil {
			return nil, err
		}
		if read == nil {
			return nil, errSidecarMailReadEmpty
		}
		return sidecarDeskMessageOf(read), nil
	})
	if sidecarMailErrorIdOf(err) == sidecarMailCodeInvalid {
		// this device holds no message with that id
		return nil, nil
	}
	return message, err
}

// See sidecarMailSentSource. A ur daemon from before this shows none.
func (self *sidecarMailOwnerSource) readSent(ctx context.Context, id string) (*sidecarDeskSent, error) {
	ref, err := sidecar.ParseMailMessageRef(id)
	if err != nil {
		return nil, nil
	}
	sent, err := sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) (*sidecarDeskSent, error) {
		backend, err := mail.readBackend()
		if err != nil {
			return nil, err
		}
		message, err := backend.readSent(ctx, ref)
		var notLanded *sidecarMailNotLandedError
		if errors.As(err, &notLanded) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return sidecarDeskSentOf(message), nil
	})
	if sidecarMailErrorIdOf(err) == sidecarMailCodeInvalid {
		return nil, nil
	}
	return sent, err
}

// See sidecarMailSentSource.
func (self *sidecarMailOwnerSource) readSentPicture(ctx context.Context, id string, number int) (*SidecarMailPictureCopy, error) {
	ref, err := sidecar.ParseMailMessageRef(id)
	if err != nil {
		return nil, err
	}
	return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) (*SidecarMailPictureCopy, error) {
		backend, err := mail.readBackend()
		if err != nil {
			return nil, err
		}
		image, err := backend.readSentPicture(ctx, ref, number)
		return sidecarMailPictureCopyOf(number, image, err)
	})
}

// The core's picture as an app draws it. One this device never shows is an answer
// and no error.
func sidecarMailPictureCopyOf(number int, image *sidecar.MailSentImage, err error) (*SidecarMailPictureCopy, error) {
	if errors.Is(err, sidecar.ErrMailSentPicture) {
		return &SidecarMailPictureCopy{Number: number, ErrorId: SidecarMailPictureRefused}, nil
	}
	if err != nil {
		return nil, err
	}
	return &SidecarMailPictureCopy{Number: number, Type: image.Type, Width: image.Width, Height: image.Height, Data: image.Data}, nil
}

// See sidecarMailWebPictureSource.
func (self *sidecarMailOwnerSource) loadPictures(ctx context.Context, id string) (string, error) {
	ref, err := sidecar.ParseMailMessageRef(id)
	if err != nil {
		return "", err
	}
	return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) (string, error) {
		backend, err := mail.readBackend()
		if err != nil {
			return "", err
		}
		load, err := backend.loadSentPictures(ctx, ref)
		if errors.Is(err, sidecar.ErrMailSentPicturesOff) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		return load.String(), nil
	})
}

// See sidecarMailWebPictureSource.
func (self *sidecarMailOwnerSource) readLoadedPicture(ctx context.Context, id string, load string, number int) (*SidecarMailPictureCopy, error) {
	ref, err := sidecar.ParseMailMessageRef(id)
	if err != nil {
		return nil, err
	}
	loadId, err := sidecar.ParseId(load)
	if err != nil {
		return nil, err
	}
	return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) (*SidecarMailPictureCopy, error) {
		backend, err := mail.readBackend()
		if err != nil {
			return nil, err
		}
		image, err := backend.readLoadedPicture(ctx, ref, loadId, number)
		return sidecarMailPictureCopyOf(number, image, err)
	})
}

// See sidecarMailFileSource. It takes the time a file needs, not a call's.
func (self *sidecarMailOwnerSource) readSentFile(ctx context.Context, id string, number int, out io.Writer) error {
	ref, err := sidecar.ParseMailMessageRef(id)
	if err != nil {
		return err
	}
	mail, err := self.mail(ctx)
	if err == nil {
		var backend sidecarMailReadBackend
		if backend, err = mail.readBackend(); err == nil {
			ctx, cancel := context.WithTimeout(ctx, mail.settings.FileTimeout)
			defer cancel()
			err = backend.readSentFile(ctx, ref, number, out)
		}
	}
	switch {
	case err == nil:
		return nil
	case errors.Is(err, sidecar.ErrMailViewEntryAbsent):
		return errSidecarMailFileGone
	}
	return sidecarMailReadErrorOf(err)
}

func sidecarDeskMessageOf(read *sidecar.MailInboxRead) *sidecarDeskMessage {
	message := &sidecarDeskMessage{
		mail: sidecarDeskMailOf(&read.MailInboxMessage), listMail: read.ListMail, text: read.Text,
		labelStatement: read.TlsStatement, replyFrom: read.ReplyFrom,
	}
	for _, header := range read.Headers {
		if header != nil {
			message.headers = append(message.headers, &SidecarMailHeader{Name: header.Name, Value: header.Value})
		}
	}
	for _, attachment := range read.Attachments {
		if attachment != nil {
			message.files = append(message.files, &SidecarMailFile{
				Name: attachment.Name, Type: attachment.Type, ByteCount: int64(min(attachment.ByteCount, math.MaxInt64)),
			})
		}
	}
	return message
}

// Who a view's member is and the store their sign-in is kept in, nil for none.
type sidecarMailStored interface {
	stored() (store *LocalState, networkId string, memberId string)
}

// What finishes this view's member's send or address once it is approved, nil where nothing here does.
func (self *sidecarMailOwnerSource) completion(mail *SidecarMail) sidecarMailCompletionBackend {
	return sidecarMailCompletionOf(mail.backend, self.memberId())
}

// The member this view is signed in as, zero where it knows none.
func (self *sidecarMailOwnerSource) memberId() sidecar.Id {
	member, ok := self.sidecarViewMember.(sidecarMailStored)
	if !ok {
		return sidecar.Id{}
	}
	_, _, text := member.stored()
	memberId, err := sidecar.ParseId(text)
	if err != nil {
		return sidecar.Id{}
	}
	return memberId
}

// See sidecarMailDeskSource. A device finishes what a person approves where it
// or its daemon holds the action, and offers that where it can keep the choice.
func (self *sidecarMailOwnerSource) readSendWhenApproved(ctx context.Context) (*sidecarDeskSendChoice, error) {
	mail, err := self.mail(ctx)
	if err != nil {
		return nil, err
	}
	member, ok := self.sidecarViewMember.(sidecarMailStored)
	if !ok {
		return &sidecarDeskSendChoice{}, nil
	}
	callCtx, cancel := context.WithTimeout(ctx, mail.settings.CallTimeout)
	defer cancel()
	if completes, err := sidecarMailCompletesOnApproval(callCtx, mail.backend, self.memberId()); err != nil || !completes {
		return &sidecarDeskSendChoice{}, err
	}
	store, networkId, memberId := member.stored()
	if store == nil {
		return &sidecarDeskSendChoice{}, nil
	}
	return &sidecarDeskSendChoice{offered: true, on: store.getSendWhenApproved(networkId, memberId)}, nil
}

// See sidecarMailDeskSource.
func (self *sidecarMailOwnerSource) setSendWhenApproved(ctx context.Context, on bool) error {
	member, ok := self.sidecarViewMember.(sidecarMailStored)
	if !ok {
		return errSidecarViewLeft
	}
	store, networkId, memberId := member.stored()
	if store == nil {
		return errSidecarViewLeft
	}
	return store.setSendWhenApproved(networkId, memberId, on)
}

// See sidecarMailDeskSource: the person's tap, which the daemon takes confirmed.
func (self *sidecarMailOwnerSource) unsubscribe(ctx context.Context, id string) (string, error) {
	ref, err := sidecar.ParseMailMessageRef(id)
	if err != nil {
		return "", sidecarMailRefusalOf(err)
	}
	mail, err := self.mail(ctx)
	if err != nil {
		return "", sidecarMailRefusalOf(err)
	}
	callCtx, cancel := context.WithTimeout(ctx, mail.settings.CallTimeout)
	defer cancel()
	backend, err := mail.readBackend()
	if err != nil {
		return "", sidecarMailRefusalOf(err)
	}
	unsubscriber, ok := backend.(sidecarMailUnsubscribeBackend)
	if !ok {
		return "", sidecarMailRefusalOf(errSidecarMailNotLanded("unsubscribe from a list"))
	}
	result, err := unsubscriber.unsubscribe(callCtx, ref)
	if err != nil {
		refusal := sidecarMailRefusalOf(err)
		if code := sidecarMailUnsubscribeCodeOf(err); strings.HasPrefix(code, sidecarMailUnsubscribeCodePrefix) {
			refusal = &sidecarMailRefusal{code: code}
		}
		return "", refusal
	}
	if result == nil {
		return "", &sidecarMailRefusal{code: sidecarMailCodeUnsubscribeUncertain, unknown: true}
	}
	switch result.State {
	case sidecar.MailUnsubscribeStateSent:
		return SidecarMailUnsubscribeSent, nil
	case sidecar.MailUnsubscribeStateQueued:
		return SidecarMailUnsubscribeQueued, nil
	case sidecar.MailUnsubscribeStateRefused:
		return SidecarMailUnsubscribeRefused, nil
	}
	// a state this app does not know is no claim that it went out
	return "", &sidecarMailRefusal{code: sidecarMailCodeUnsubscribeUncertain, unknown: true}
}

// Runs a person's act on this Sidecar's mail, once, bounded as the mail's other
// calls are, and has the book read again after it.
func sidecarMailOwnerWrite[T any](
	self *sidecarMailOwnerSource,
	ctx context.Context,
	write func(ctx context.Context, mail *SidecarMail) (T, error),
) (T, error) {
	var none T
	mail, err := self.mail(ctx)
	if err != nil {
		return none, sidecarMailRefusalOf(err)
	}
	callCtx, cancel := context.WithTimeout(ctx, mail.settings.CallTimeout)
	defer cancel()
	answer, err := write(callCtx, mail)
	if err != nil {
		return none, sidecarMailRefusalOf(err)
	}
	mail.Book().change()
	return answer, nil
}

// See sidecarBurnerHomeSource: the name of the person signed in to the api.
func (self *sidecarMailOwnerSource) readProfileName(ctx context.Context) (string, error) {
	if self.api == nil {
		return "", nil
	}
	type answer struct {
		name string
		err  error
	}
	answers := make(chan answer, 1)
	self.api.GetNetworkUser(connect.NewApiCallback(func(result *GetNetworkUserResult, err error) {
		read := answer{err: err}
		if err == nil && result != nil && result.NetworkUser != nil {
			read.name = result.NetworkUser.UserName
		}
		select {
		case answers <- read:
		default:
		}
	}))
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case read := <-answers:
		return read.name, read.err
	}
}

// See sidecarBurnerHomeSource.
func (self *sidecarMailOwnerSource) readStatus(ctx context.Context) (*sidecarDeskStatus, error) {
	return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) (*sidecarDeskStatus, error) {
		backend, err := mail.readBackend()
		if err != nil {
			return nil, err
		}
		status, err := backend.status(ctx)
		if err != nil {
			return nil, err
		}
		if status == nil {
			return nil, errSidecarMailReadEmpty
		}
		own := &sidecarDeskStatus{
			enabled: status.Enabled, storageFull: status.StorageFull, receiving: status.Receiving, serving: status.Serving,
			receiverProblem: status.ReceiverProblem != "" && !status.NotReceiver, receiverApprovalId: status.ReceiverApprovalId, receiverRefused: status.ReceiverRefused,
			receiveEndMillis: status.ReceiveEndTimeMillis, offHere: status.OffHere,
			indexer: SidecarMailIndexerUnknown,
		}
		switch {
		case status.MailIndexerKnown && status.MailIndexer:
			own.indexer = SidecarMailIndexerStanding
		case status.MailIndexerKnown:
			own.indexer = SidecarMailIndexerNone
		}
		return own, nil
	})
}

// See sidecarBurnerHomeSource. What a login makes is left out whoever answers it.
func (self *sidecarMailOwnerSource) readMailedCodes(ctx context.Context, sinceMillis int64) ([]*sidecarDeskMailedCode, error) {
	return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) ([]*sidecarDeskMailedCode, error) {
		codes, err := mail.backend.mailedCodes(ctx, time.UnixMilli(sinceMillis))
		if err != nil {
			return nil, err
		}
		mailed := []*sidecarDeskMailedCode{}
		for _, code := range codes {
			if code.Source == sidecarOneTimeCodeSourceMail && code.EntryId == nil {
				mailed = append(mailed, &sidecarDeskMailedCode{code: code.Code, address: code.Address, timeMillis: code.TimeMillis})
			}
		}
		return mailed, nil
	})
}

// See sidecarAddressSource.
func (self *sidecarMailOwnerSource) checkAddress(ctx context.Context, localPart string) (*sidecarDeskAddressCheck, error) {
	return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) (*sidecarDeskAddressCheck, error) {
		address, available, reason, err := mail.Book().checkAddress(ctx, localPart)
		if err != nil {
			return nil, err
		}
		return &sidecarDeskAddressCheck{address: address, available: available, reason: reason}, nil
	})
}

// See sidecarAddressSource: a person's act.
func (self *sidecarMailOwnerSource) createAddress(ctx context.Context, localPart string, pending func(approvalId string)) (string, error) {
	mail, err := self.mail(ctx)
	if err != nil {
		return "", sidecarMailRefusalOf(err)
	}
	address, err := func() (string, error) {
		if backend := self.completion(mail); backend != nil && pending != nil {
			// until the approval's own end, the withdrawal or the mail's close
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			defer context.AfterFunc(mail.ctx, cancel)()
			return backend.createAddressOnApproval(ctx, localPart, func(id sidecar.Id) {
				pending(id.String())
			})
		}
		callCtx, cancel := context.WithTimeout(ctx, mail.settings.CallTimeout)
		defer cancel()
		alias, err := mail.backend.createAlias(callCtx, localPart)
		if err != nil {
			return "", err
		}
		return alias.Address, nil
	}()
	if err != nil {
		if errors.Is(err, sidecar.ErrApprovalDenied) {
			mail.Book().change()
		}
		return "", sidecarMailRefusalOf(err)
	}
	mail.Book().change()
	return address, nil
}

// See sidecarAddressSource.
func (self *sidecarMailOwnerSource) withdrawApproval(approvalId string) bool {
	mail := self.owner.GetMail()
	return mail != nil && mail.WithdrawApproval(approvalId)
}

// See sidecarBurnerHomeSource.
func (self *sidecarMailOwnerSource) setPreference(ctx context.Context, address string, change *sidecarDeskPreferenceChange) error {
	mail, err := self.mail(ctx)
	if err != nil {
		return sidecarMailRefusalOf(err)
	}
	callCtx, cancel := context.WithTimeout(ctx, mail.settings.CallTimeout)
	defer cancel()
	backend, ok := mail.backend.(sidecarMailInboxSettingsBackend)
	if !ok {
		return sidecarMailRefusalOf(errSidecarMailNotLanded("change inbox settings"))
	}
	if err := backend.setInboxSettings(callCtx, &sidecar.MailInboxPreferenceUpdate{
		Address: address, DisplayName: change.displayName, InAllInboxes: change.inAllInboxes,
	}); err != nil {
		return sidecarMailRefusalOf(err)
	}
	mail.Book().change()
	if change.inAllInboxes != nil {
		mail.Inbox().change()
	}
	return nil
}

// Why a write was not done, by the mail's codes.
func sidecarMailRefusalOf(err error) error {
	var pending *sidecar.ApprovalPendingError
	if errors.As(err, &pending) {
		return &sidecarMailRefusal{approvalId: newId([16]byte(pending.ApprovalId)).String()}
	}
	var readError *sidecarReadError
	if errors.As(err, &readError) {
		return &sidecarMailRefusal{code: readError.id}
	}
	var refusal *sidecarControlError
	return &sidecarMailRefusal{
		code: sidecarMailCodeOf(err),
		// it was asked, and no answer came
		unknown: errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) ||
			errors.Is(err, errSidecarMailReadEmpty) || errors.Is(err, errSidecarRemoteClosed) ||
			errors.Is(err, sidecar.ErrMailSendUncertain) || errors.Is(err, sidecar.ErrMailConfigUncertain) ||
			errors.As(err, &refusal) && refusal.Code == sidecarControlCodeTimeout,
	}
}

func sidecarDeskMailOf(message *sidecar.MailInboxMessage) *sidecarDeskMail {
	mail := &sidecarDeskMail{
		id:              message.Id,
		repoId:          message.RepoId.String(),
		address:         message.Address,
		addressKind:     message.AddressKind,
		burnerLabel:     message.BurnerLabel,
		categoryLabel:   message.CategoryLabel,
		timeMillis:      int64(message.TimeMillis),
		from:            message.From,
		subject:         message.Subject,
		snippet:         message.Snippet,
		attachmentCount: message.AttachmentCount,
		seen:            message.Seen,
		flagged:         message.Flagged,
		trash:           message.Trash,
		archived:        message.Archived,
		sent:            slices.Contains(message.Labels, sidecar.MailLabelSent),
		spam:            message.Spam,
		spamScore:       int(message.SpamScore),
		verdict:         message.Verdict,
		tlsLabel:        message.TlsLabel,
		code:            message.Code,
	}
	if message.RepoId == (sidecar.Id{}) {
		mail.repoId = ""
	}
	switch message.SpamReason {
	case "":
	case sidecar.MailInboxSpamReasonVerdict:
		mail.spamReason = SidecarMailSpamVerdict
	case sidecar.MailInboxSpamReasonSenderCheck:
		mail.spamReason = SidecarMailSpamSenderCheck
	case sidecar.MailInboxSpamReasonFilter:
		mail.spamReason = SidecarMailSpamFilter
	default:
		mail.spamReason = SidecarMailSpamOther
	}
	return mail
}

func sidecarDeskBookOf(state *sidecarMailBookState) *sidecarDeskBook {
	idText := func(id *Id) string {
		if id == nil {
			return ""
		}
		return id.String()
	}
	preferenceOf := func(preference *sidecar.MailInboxPreference) sidecarDeskPreference {
		if preference == nil {
			return sidecarDeskPreference{inAllInboxes: true, notify: true}
		}
		return sidecarDeskPreference{
			displayName: preference.DisplayName, inAllInboxes: preference.InAllInboxes, notify: preference.Notify,
		}
	}
	siteOf := func(site *sidecarMailBookSite) *sidecarDeskSite {
		return &sidecarDeskSite{
			entryId: idText(site.EntryId), address: site.Address, title: site.Title, username: site.Username, urls: site.Urls,
			hasPassword: site.HasPassword, hasNotes: site.HasNotes, hasCode: site.HasTotp, hasPasskey: site.HasPasskey,
			createdMillis: site.CreatedMillis, updatedMillis: site.UpdatedMillis, burned: site.State == sidecarDeskCategoryBurned,
		}
	}
	book := &sidecarDeskBook{coverage: state.Coverage}
	if place := state.Place; place != nil {
		book.place = &sidecarDeskPlace{
			mode: place.Mode, receiver: place.Receiver, receiverClientId: idText(place.ReceiverClientId),
			receiverOnline: place.ReceiverOnline, offlineSinceMillis: place.OfflineSinceMillis, offers: place.Offers,
		}
	}
	for _, address := range state.Addresses {
		book.addresses = append(book.addresses, &sidecarDeskAddress{
			address: address.Address, kind: address.Kind, known: address.Known, mine: address.Mine,
			sidecarDeskPreference: preferenceOf(address.MailInboxPreference),
		})
	}
	for _, group := range state.Groups {
		own := &sidecarDeskGroup{
			address: group.Address, localPart: group.LocalPart, repoId: idText(group.RepoId), known: group.Known, manages: group.Manages,
			sidecarDeskPreference: preferenceOf(group.MailInboxPreference),
		}
		for _, member := range group.Members {
			own.members = append(own.members, &sidecarDeskMember{
				memberId: idText(member.MemberId), me: member.Me, addresses: member.Addresses,
			})
		}
		book.groups = append(book.groups, own)
	}
	for _, category := range state.Categories {
		own := &sidecarDeskCategory{
			label: category.Label, domain: category.Domain, currentAddress: category.CurrentAddress, addresses: category.Addresses,
			state: category.State, replying: category.Replying, createdMillis: category.CreatedMillis,
		}
		for _, site := range category.Sites {
			own.sites = append(own.sites, siteOf(site))
		}
		for _, address := range category.AddressHistory {
			own.history = append(own.history, &sidecarDeskCategoryAddress{
				address: address.Address, label: address.Label, current: address.Current, state: address.State,
				rotatedMillis: address.RotatedMillis, endsMillis: address.EndsAtMs,
			})
		}
		book.categories = append(book.categories, own)
	}
	for _, entry := range state.Entries {
		book.entries = append(book.entries, siteOf(entry))
	}
	for _, person := range state.People {
		book.people = append(book.people, &sidecarDeskPerson{
			memberId: idText(person.MemberId), role: person.Role, me: person.Me, addresses: person.Addresses,
		})
	}
	for _, part := range state.Unavailable {
		if book.unavailable == nil {
			book.unavailable = map[string]string{}
		}
		book.unavailable[part.Part] = part.Code
	}
	return book
}
