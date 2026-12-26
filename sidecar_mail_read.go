//go:build !ios_extension && !js

// Reading mail on SidecarMail's backends (DESIGN.md §15.7, §15.9, §18.5; DESIGN-UI.md's B1, B3, B4, B12, B14 and B20;
// UI-HANDOFF.md section 5.4's sdk-mail-read): what the Burner inbox (sidecar_mail_inbox.go) and MarkSeen ask, each the
// core's MailClient inbox call of the same name on the local backend (sidecar/mail_inbox.go), or on the remote one ur
// daemon's method that calls it, so both answer the core's types and a desktop app shows what its daemon holds.
//
//	list      ListSelected; the daemon's mail.list, a plain read sent unconfirmed: the daemon taints the runs a
//	          harness process above the caller binds before outside mail goes out, which an app's process has none of
//	read      ReadMessage; mail.read, alike
//	unread    Unread; mail.unread, a plain read of counts
//	search    SearchMessages; mail.search, sent as mail.list is
//	sends     ListSends; mail.sends, a plain read as mail.send_result is
//	flags     SetMessageFlags; mail.flags, a Confirm method the backend sends confirmed, the bound call being the
//	          person's act in the app's UI (D-CORE-13), so no MCP session or hook flags mail through it (Q-MAILCAL-4);
//	          the archive label among them (QD-1477), which both backends take as the core's MailInboxFlags.Archive
//	status    Status, mail's own and this device's receiver's; mail.status, as ur mail status reads it
//	hints     the local core's new-mail hint (MailClient.ImapHints), which rises at each message its ingest writes and
//	          each flag write; the remote backend has none, so the inbox's refresh tells another device's change
//
// MarkSeen is the seen flag alone, for a person's "Mark these read" (DESIGN-COMPUTE.md's §7.6 summary card,
// MAILCAL-M13-10), which builds its card on it. Nothing here logs a message id, an address or a subject (I-13).

package sdk

import (
	"context"
	"errors"
	"fmt"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// The control methods the remote backend's reads call, as cli's daemon_mail.go and cmd_mail.go name them.
const (
	sidecarControlMethodMailList   = "mail.list"
	sidecarControlMethodMailRead   = "mail.read"
	sidecarControlMethodMailUnread = "mail.unread"
	sidecarControlMethodMailSearch = "mail.search"
	sidecarControlMethodMailSends  = "mail.sends"
	sidecarControlMethodMailFlags  = "mail.flags"
	sidecarControlMethodMailStatus = "mail.status"
)

// A list a backend reads: the folder by its word, a selection, and the page's place and size. Its words parse
// before any backend reads it (sidecarMailListRequest.parse).
type sidecarMailListRequest struct {
	// inbox (the default), sent, spam, trash, archive (QD-1477's archive label), all or label (sidecar.ParseMailFolder).
	Folder string `json:"folder,omitempty"`
	Label  string `json:"label,omitempty"`
	// Messages to these addresses, to any name of these burners, or every inbox and group but the categories.
	Addresses    []string `json:"addresses,omitempty"`
	BurnerLabels []string `json:"burner_labels,omitempty"`
	Inboxes      bool     `json:"inboxes,omitempty"`
	// A next_cursor an earlier page answered; "" for the newest.
	Cursor string `json:"cursor,omitempty"`
	// The most messages; 0 for the core's page size.
	Limit int `json:"limit,omitempty"`
}

// The core's list of the request, or its refusal: a folder or cursor out of shape, a negative limit, or a selection
// the core would refuse.
func (self *sidecarMailListRequest) parse() (*sidecar.MailInboxSelect, *sidecar.MailListArgs, error) {
	folder, err := sidecar.ParseMailFolder(self.Folder, self.Label)
	if err != nil {
		return nil, nil, err
	}
	if self.Limit < 0 {
		return nil, nil, fmt.Errorf("%w: a page's limit is not negative", sidecar.ErrMailClientInvalid)
	}
	args := &sidecar.MailListArgs{Folder: folder, Label: self.Label, Limit: self.Limit}
	if self.Cursor != "" {
		if args.After, err = sidecar.ParseMailListCursor(self.Cursor); err != nil {
			return nil, nil, err
		}
	}
	if self.Inboxes && (0 < len(self.Addresses) || 0 < len(self.BurnerLabels)) {
		return nil, nil, fmt.Errorf("%w: All inboxes names no address or burner", sidecar.ErrMailClientInvalid)
	}
	selection := &sidecar.MailInboxSelect{
		Addresses: append([]string{}, self.Addresses...), BurnerLabels: append([]string{}, self.BurnerLabels...), Inboxes: self.Inboxes,
	}
	return selection, args, nil
}

// A search a backend runs: its words, and what it covers beside the inboxes' latest months.
type sidecarMailSearchRequest struct {
	Text string `json:"text"`
	// Spam and Trash, which a search leaves out unless asked.
	Spam  bool `json:"spam,omitempty"`
	Trash bool `json:"trash,omitempty"`
	// "Search older mail" (B5): the whole mailbox, which the network's indexer may answer.
	Older bool `json:"older,omitempty"`
	// The most messages; 0 for the core's page size.
	Limit int `json:"limit,omitempty"`
}

// A list of the member's sends a backend reads: the Sent folder's from a page's place, or the open ones.
type sidecarMailSendsRequest struct {
	// The sends on their way or needing the person alone, in one answer that takes no cursor.
	Open bool `json:"open,omitempty"`
	// A next_cursor an earlier page answered; "" for the newest.
	Cursor string `json:"cursor,omitempty"`
	// The most sends; 0 for the core's bound.
	Limit int `json:"limit,omitempty"`
}

// The core's list args of the request, or its refusal: a cursor out of shape or beside open, or a negative limit.
func (self *sidecarMailSendsRequest) parse() (*sidecar.MailSendListArgs, error) {
	if self.Limit < 0 {
		return nil, fmt.Errorf("%w: a page's limit is not negative", sidecar.ErrMailClientInvalid)
	}
	args := &sidecar.MailSendListArgs{Open: self.Open, Limit: self.Limit}
	if self.Cursor != "" {
		after, err := sidecar.ParseMailListCursor(self.Cursor)
		if err != nil {
			return nil, err
		}
		args.After = after
	}
	if args.Open && args.After != nil {
		return nil, fmt.Errorf("%w: the open sends come in one answer", sidecar.ErrMailClientInvalid)
	}
	return args, nil
}

// Mail's status as the inbox shows it: mail's own, this device's receiver's and whether a mail indexer stands, with
// §15.6's prompt while none does (MailClient.Status). Names no host or key.
type sidecarMailStatus struct {
	// Mail is on for the network.
	Enabled bool `json:"enabled"`
	// The network is at or past its storage limit, so its receivers defer mail (§20.7); false where it was not read.
	StorageFull bool `json:"storage_full,omitempty"`
	// This device runs a receiver, which on an app host listens only while the app is open; it holds a registration;
	// and it serves.
	Receiving bool `json:"receiving"`
	Listening bool `json:"listening"`
	Serving   bool `json:"serving"`
	// Why the receiver does not run or serve, "" when it does.
	ReceiverProblem string `json:"receiver_problem,omitempty"`
	// Whether a mail indexer stands for the network, and whether that could be told.
	MailIndexer      bool `json:"mail_indexer"`
	MailIndexerKnown bool `json:"mail_indexer_known"`
	// §15.6's prompt while mail is on and no mail indexer stands.
	Prompt string `json:"prompt,omitempty"`
	// What the member is told of an indexer enclave that reads their incoming mail, from its designation on
	// (DESIGN-COMPUTE §11.10): who set it up and where it runs, from when, and what it reads. Text is all of it in words.
	IndexerNotice *sidecarMailIndexerNotice `json:"indexer_notice,omitempty"`
	// The mail apps on other computers that ur daemon's mail server told of: each connects without post-quantum
	// protection or was refused for its TLS (D-MAIL-11). Text says which in words, with what the person can do.
	MailApps []*sidecarMailApp `json:"mail_apps,omitempty"`
}

// What the inbox and MarkSeen ask of SidecarMail's backend: the core's MailClient (sidecarMailCoreBackend) or ur
// daemon's methods (sidecarMailRemoteBackend), which answer the same types.
type sidecarMailReadBackend interface {
	listMessages(ctx context.Context, request *sidecarMailListRequest) (*sidecar.MailInboxPage, error)
	readMessage(ctx context.Context, ref sidecar.MailMessageRef) (*sidecar.MailInboxRead, error)
	unread(ctx context.Context) (*sidecar.MailInboxUnread, error)
	searchMessages(ctx context.Context, request *sidecarMailSearchRequest) (*sidecar.MailSearchPage, error)
	listSends(ctx context.Context, request *sidecarMailSendsRequest) (*sidecar.MailSendPage, error)
	setFlags(ctx context.Context, refs []sidecar.MailMessageRef, flags *sidecar.MailInboxFlags) (*sidecar.MailInboxFlagsResult, error)
	status(ctx context.Context) (*sidecarMailStatus, error)
	// A revision that rises at each new message this host's core writes, and a channel that closes at the next; a nil
	// channel where the backend hears of none.
	hints() (uint64, <-chan struct{})
}

// This mail's read backend, or the error every read answers where it has none.
func (self *SidecarMail) readBackend() (sidecarMailReadBackend, error) {
	backend, ok := self.backend.(sidecarMailReadBackend)
	if !ok {
		return nil, errSidecarMailNotLanded("read mail")
	}
	return backend, nil
}

// The messages ids name, each <yyyymm>/<message id> as a list names it, or the refusal of the first out of shape.
func sidecarMailRefsOf(messageIds []string) ([]sidecar.MailMessageRef, error) {
	refs := make([]sidecar.MailMessageRef, 0, len(messageIds))
	for _, messageId := range messageIds {
		ref, err := sidecar.ParseMailMessageRef(messageId)
		if err != nil {
			return nil, err
		}
		refs = append(refs, ref)
	}
	return refs, nil
}

// Marks the messages messageIds names read, each <yyyymm>/<message id> as the inbox's lists and the daemon name it: a
// person's act in the app's UI, such as the summary card's "Mark these read" (MAILCAL-M13-10), never an agent's
// (Q-MAILCAL-3). The seen flag goes to the member's own mailbox, a group message's included (§15.7). Answers once,
// on a Go thread: Ok once every message is marked, else a refusal with nothing marked, MAIL_INVALID for an id out of
// shape or a message this device's view does not hold.
func (self *SidecarMail) MarkSeen(messageIds *StringList, callback SidecarResultCallback) {
	trace(func() {
		ids := []string{}
		if messageIds != nil {
			ids = messageIds.getAll()
		}
		sidecarMailAnswer(self, func(ctx context.Context) *SidecarResult {
			if err := self.callErr(); err != nil {
				return sidecarMailResultOf("", err)
			}
			refs, err := sidecarMailRefsOf(ids)
			if err != nil || len(refs) == 0 {
				return sidecarMailInvalid("name each message by its id, as a list names it")
			}
			backend, err := self.readBackend()
			if err != nil {
				return sidecarMailResultOf("", err)
			}
			seen := true
			if _, err := backend.setFlags(ctx, refs, &sidecar.MailInboxFlags{Seen: &seen}); err != nil {
				return sidecarMailResultOf("", err)
			}
			// the inbox's listeners, where Inbox made it, hear of it as of any of its own actions
			inbox := func() *SidecarMailInbox {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				return self.inbox
			}()
			if inbox != nil {
				inbox.change()
			}
			return &SidecarResult{Ok: true}
		}, connect.ApiCallback[*SidecarResult](callback))
	})
}

// See sidecarMailReadBackend: MailClient.ListSelected over the request's parsed words.
func (self *sidecarMailCoreBackend) listMessages(ctx context.Context, request *sidecarMailListRequest) (*sidecar.MailInboxPage, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	selection, args, err := request.parse()
	if err != nil {
		return nil, err
	}
	return self.client.ListSelected(ctx, selection, args)
}

// See sidecarMailReadBackend.
func (self *sidecarMailCoreBackend) readMessage(ctx context.Context, ref sidecar.MailMessageRef) (*sidecar.MailInboxRead, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	return self.client.ReadMessage(ctx, ref)
}

// See sidecarMailReadBackend.
func (self *sidecarMailCoreBackend) unread(ctx context.Context) (*sidecar.MailInboxUnread, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	return self.client.Unread(ctx)
}

// See sidecarMailReadBackend.
func (self *sidecarMailCoreBackend) searchMessages(ctx context.Context, request *sidecarMailSearchRequest) (*sidecar.MailSearchPage, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	return self.client.SearchMessages(ctx, &sidecar.MailSearchArgs{
		Text: request.Text, IncludeSpam: request.Spam, IncludeTrash: request.Trash, More: request.Older, PageSize: request.Limit,
	})
}

// See sidecarMailReadBackend: MailClient.ListSends over the request's parsed words.
func (self *sidecarMailCoreBackend) listSends(ctx context.Context, request *sidecarMailSendsRequest) (*sidecar.MailSendPage, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	args, err := request.parse()
	if err != nil {
		return nil, err
	}
	return self.client.ListSends(ctx, args)
}

// See sidecarMailReadBackend: the person's act in the app's UI, which reaches the core's flag writer directly.
func (self *sidecarMailCoreBackend) setFlags(ctx context.Context, refs []sidecar.MailMessageRef, flags *sidecar.MailInboxFlags) (*sidecar.MailInboxFlagsResult, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	return self.client.SetMessageFlags(ctx, refs, flags)
}

// See sidecarMailReadBackend: MailClient.Status, a part it could not read left unknown.
func (self *sidecarMailCoreBackend) status(ctx context.Context) (*sidecarMailStatus, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	status, err := self.client.Status(ctx)
	if err != nil {
		return nil, err
	}
	bound := &sidecarMailStatus{
		Enabled: status.Enabled, Receiving: status.Receiver.Running, Listening: status.Receiver.Listening, Serving: status.Receiver.Serving,
		ReceiverProblem: status.Receiver.Problem, MailIndexer: status.MailIndexer, MailIndexerKnown: status.MailIndexerKnown, Prompt: status.Prompt,
		IndexerNotice: sidecarMailIndexerNoticeOf(status.IndexerNotice),
	}
	if status.Network != nil {
		bound.StorageFull = status.Network.StorageFull
	}
	return bound, nil
}

// See sidecarMailReadBackend: IMAP's IDLE hint, which the core raises at each message its ingest writes, each group
// reference and each flag write.
func (self *sidecarMailCoreBackend) hints() (uint64, <-chan struct{}) {
	if self.client == nil {
		return 0, nil
	}
	revision, changed := self.client.ImapHints()
	return revision, changed
}

// mail.list's params: the request's words with the pairing's network.
type sidecarControlMailListParams struct {
	Network string `json:"network,omitempty"`
	sidecarMailListRequest
}

// mail.search's params: the request's words with the pairing's network.
type sidecarControlMailSearchParams struct {
	Network string `json:"network,omitempty"`
	sidecarMailSearchRequest
}

// mail.sends' params: the request's words with the pairing's network.
type sidecarControlMailSendsParams struct {
	Network string `json:"network,omitempty"`
	sidecarMailSendsRequest
}

// mail.sends' reply (sidecar.DaemonMailSendsReply), which phones' builds, linking no daemon, cannot read.
type sidecarControlMailSendsReply struct {
	Sends      []*sidecarControlMailSend `json:"sends"`
	NextCursor string                    `json:"next_cursor,omitempty"`
	More       bool                      `json:"more,omitempty"`
	Untold     bool                      `json:"untold,omitempty"`
	Unreadable int                       `json:"unreadable"`
}

// One send of it (sidecar.DaemonMailSendsEntry), its outcomes as mail.send_result's.
type sidecarControlMailSend struct {
	SendId     *sidecar.Id                        `json:"send_id,omitempty"`
	State      string                             `json:"state,omitempty"`
	TimeMillis uint64                             `json:"time_millis"`
	Message    *sidecar.MailInboxMessage          `json:"message,omitempty"`
	Domains    []*sidecarControlMailDomainOutcome `json:"domains"`
}

// mail.read's params and reply.
type sidecarControlMailReadParams struct {
	Network string `json:"network,omitempty"`
	Id      string `json:"id"`
}

type sidecarControlMailReadReply struct {
	Message *sidecar.MailInboxRead `json:"message"`
}

// mail.flags' params.
type sidecarControlMailFlagsParams struct {
	Network string   `json:"network,omitempty"`
	Ids     []string `json:"ids"`
	sidecar.MailInboxFlags
}

// mail.status's reply, the fields the inbox shows of ur mail status's.
type sidecarControlMailStatusReply struct {
	Enabled          bool   `json:"enabled"`
	StorageFull      bool   `json:"storage_full,omitempty"`
	Receiving        bool   `json:"receiving"`
	Listening        bool   `json:"listening"`
	Serving          bool   `json:"serving"`
	Problem          string `json:"problem,omitempty"`
	MailIndexer      bool   `json:"mail_indexer"`
	MailIndexerKnown bool   `json:"mail_indexer_known"`
	Prompt           string `json:"prompt,omitempty"`

	IndexerNotice *sidecar.MailIndexerNotice   `json:"indexer_notice,omitempty"`
	MailApps      []*sidecar.MailAppConnection `json:"mail_apps,omitempty"`
}

// The core's mail app with its words, which an app shows whole.
type sidecarMailApp struct {
	*sidecar.MailAppConnection
	Text string `json:"text"`
}

// The mail apps as the inbox shows them, nil for none.
func sidecarMailAppsOf(connections []*sidecar.MailAppConnection) []*sidecarMailApp {
	var apps []*sidecarMailApp
	for _, connection := range connections {
		if connection != nil {
			apps = append(apps, &sidecarMailApp{MailAppConnection: connection, Text: connection.Text()})
		}
	}
	return apps
}

// The core's notice with its words, which an app shows whole.
type sidecarMailIndexerNotice struct {
	*sidecar.MailIndexerNotice
	Text string `json:"text"`
}

// The notice as the inbox shows it, nil for none.
func sidecarMailIndexerNoticeOf(notice *sidecar.MailIndexerNotice) *sidecarMailIndexerNotice {
	if notice == nil {
		return nil
	}
	return &sidecarMailIndexerNotice{MailIndexerNotice: notice, Text: notice.Text()}
}

// A null reply of a read: none.
var errSidecarMailReadEmpty = errors.New("mail: the daemon answered nothing")

// See sidecarMailReadBackend: the daemon's mail.list, a plain read sent unconfirmed (the file's comment).
func (self *sidecarMailRemoteBackend) listMessages(ctx context.Context, request *sidecarMailListRequest) (*sidecar.MailInboxPage, error) {
	if _, _, err := request.parse(); err != nil {
		return nil, err
	}
	var reply *sidecar.MailInboxPage
	params := &sidecarControlMailListParams{Network: self.network(), sidecarMailListRequest: *request}
	if err := self.remote.call(ctx, sidecarControlMethodMailList, params, false, &reply); err != nil {
		return nil, sidecarMailRemoteErr(err, "list mail through its daemon")
	}
	if reply == nil {
		return nil, errSidecarMailReadEmpty
	}
	if reply.Messages == nil {
		reply.Messages = []*sidecar.MailInboxMessage{}
	}
	return reply, nil
}

// See sidecarMailReadBackend: the daemon's mail.sends, a plain read sent unconfirmed.
func (self *sidecarMailRemoteBackend) listSends(ctx context.Context, request *sidecarMailSendsRequest) (*sidecar.MailSendPage, error) {
	if _, err := request.parse(); err != nil {
		return nil, err
	}
	var reply *sidecarControlMailSendsReply
	params := &sidecarControlMailSendsParams{Network: self.network(), sidecarMailSendsRequest: *request}
	if err := self.remote.call(ctx, sidecarControlMethodMailSends, params, false, &reply); err != nil {
		return nil, sidecarMailRemoteErr(err, "list sends through its daemon")
	}
	if reply == nil {
		return nil, errSidecarMailReadEmpty
	}
	page := &sidecar.MailSendPage{
		Sends: []*sidecar.MailSendEntry{}, NextCursor: reply.NextCursor, More: reply.More, Untold: reply.Untold, Unreadable: reply.Unreadable,
	}
	for _, send := range reply.Sends {
		if send == nil {
			continue
		}
		page.Sends = append(page.Sends, &sidecar.MailSendEntry{
			SendId: send.SendId, State: send.State, TimeMillis: send.TimeMillis, Message: send.Message,
			Domains: (&sidecarControlMailSendResultReply{Domains: send.Domains}).smtpSendResult().Domains,
		})
	}
	return page, nil
}

// See sidecarMailReadBackend: the daemon's mail.read, a plain read sent unconfirmed.
func (self *sidecarMailRemoteBackend) readMessage(ctx context.Context, ref sidecar.MailMessageRef) (*sidecar.MailInboxRead, error) {
	reply := &sidecarControlMailReadReply{}
	params := &sidecarControlMailReadParams{Network: self.network(), Id: ref.String()}
	if err := self.remote.call(ctx, sidecarControlMethodMailRead, params, false, reply); err != nil {
		return nil, sidecarMailRemoteErr(err, "read mail through its daemon")
	}
	if reply.Message == nil {
		return nil, errSidecarMailReadEmpty
	}
	return reply.Message, nil
}

// See sidecarMailReadBackend: the daemon's mail.unread, a plain read sent unconfirmed.
func (self *sidecarMailRemoteBackend) unread(ctx context.Context) (*sidecar.MailInboxUnread, error) {
	var reply *sidecar.MailInboxUnread
	if err := self.remote.call(ctx, sidecarControlMethodMailUnread, &sidecarControlMailParams{Network: self.network()}, false, &reply); err != nil {
		return nil, sidecarMailRemoteErr(err, "count unread mail through its daemon")
	}
	if reply == nil {
		return nil, errSidecarMailReadEmpty
	}
	return reply, nil
}

// See sidecarMailReadBackend: the daemon's mail.search, a plain read sent unconfirmed.
func (self *sidecarMailRemoteBackend) searchMessages(ctx context.Context, request *sidecarMailSearchRequest) (*sidecar.MailSearchPage, error) {
	var reply *sidecar.MailSearchPage
	params := &sidecarControlMailSearchParams{Network: self.network(), sidecarMailSearchRequest: *request}
	if err := self.remote.call(ctx, sidecarControlMethodMailSearch, params, false, &reply); err != nil {
		return nil, sidecarMailRemoteErr(err, "search mail through its daemon")
	}
	if reply == nil {
		return nil, errSidecarMailReadEmpty
	}
	return reply, nil
}

// See sidecarMailReadBackend: the daemon's mail.flags, a Confirm method sent confirmed, the bound call being the
// person's act in the app's UI. On a session of its own, as a send is, since the daemon's request may wait for a key's log.
func (self *sidecarMailRemoteBackend) setFlags(ctx context.Context, refs []sidecar.MailMessageRef, flags *sidecar.MailInboxFlags) (*sidecar.MailInboxFlagsResult, error) {
	params := &sidecarControlMailFlagsParams{Network: self.network(), Ids: []string{}, MailInboxFlags: *flags}
	for _, ref := range refs {
		params.Ids = append(params.Ids, ref.String())
	}
	reply := &sidecar.MailInboxFlagsResult{}
	if err := sidecarCallApart(ctx, self.remote, sidecarControlMethodMailFlags, params, true, reply); err != nil {
		return nil, sidecarMailRemoteErr(err, "flag mail through its daemon")
	}
	return reply, nil
}

// See sidecarMailReadBackend: the daemon's mail.status, a plain read sent unconfirmed.
func (self *sidecarMailRemoteBackend) status(ctx context.Context) (*sidecarMailStatus, error) {
	reply := &sidecarControlMailStatusReply{}
	if err := self.remote.call(ctx, sidecarControlMethodMailStatus, &sidecarControlMailParams{Network: self.network()}, false, reply); err != nil {
		return nil, sidecarMailRemoteErr(err, "read mail's status through its daemon")
	}
	return &sidecarMailStatus{
		Enabled: reply.Enabled, StorageFull: reply.StorageFull, Receiving: reply.Receiving, Listening: reply.Listening, Serving: reply.Serving,
		ReceiverProblem: reply.Problem, MailIndexer: reply.MailIndexer, MailIndexerKnown: reply.MailIndexerKnown, Prompt: reply.Prompt,
		IndexerNotice: sidecarMailIndexerNoticeOf(reply.IndexerNotice), MailApps: sidecarMailAppsOf(reply.MailApps),
	}, nil
}

// See sidecarMailReadBackend: none, so the inbox's refresh tells what the daemon's mail took.
func (self *sidecarMailRemoteBackend) hints() (uint64, <-chan struct{}) {
	return 0, nil
}

var (
	_ sidecarMailReadBackend = (*sidecarMailCoreBackend)(nil)
	_ sidecarMailReadBackend = (*sidecarMailRemoteBackend)(nil)
)
