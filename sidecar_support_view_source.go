//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_support_view_source.go -- the Support tab's reads and writes over one
// Sidecar, on its core or its daemon (SidecarSupport). The conversation is read
// by pages, which mark nothing, on one handle that keeps to the person it was
// opened for.

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// The disclosure every message to support goes under (DESIGN-COMPUTE.md 28.13).
const sidecarSupportDisclosureId = "support:urnetwork"

type sidecarSupportCoreSource struct {
	owner   *Sidecar
	support *SidecarSupport
	// whose sign-in it is, nil in ur.io's page
	api *Api

	stateLock sync.Mutex
	// reads the pages and marks their replies: see page
	reading *SidecarSupport
}

func newSidecarSupportCoreSource(owner *Sidecar) *sidecarSupportCoreSource {
	support := owner.Support()
	return &sidecarSupportCoreSource{owner: owner, support: support, reading: support}
}

// Opens the Support tab's controller for the member signed in to api. It shows
// nothing once they are not.
func (self *Sidecar) OpenSupportViewController(api *Api) *SidecarSupportViewController {
	source := newSidecarSupportCoreSource(self)
	source.api = api
	return newSidecarSupportViewController(source.support.ctx(), newSidecarViewMember(self, api), source, defaultSidecarSupportViewSettings())
}

// See sidecarSupportViewSource.
func (self *sidecarSupportCoreSource) ownerId() string {
	if sidecarId := self.owner.GetSidecarId(); sidecarId != nil {
		return sidecarId.String()
	}
	return ""
}

// See sidecarSupportViewSource.
func (self *sidecarSupportCoreSource) personId() string {
	return sidecarSupportPersonOf(self.api).id()
}

// Whether the core, or the daemon in the core's words, refused a handle's
// reading.
func sidecarSupportReadingEnded(err error) bool {
	var remote *sidecarControlError
	return errors.Is(err, sidecar.ErrSupportUnavailable) ||
		errors.As(err, &remote) && remote.Message == sidecar.ErrSupportUnavailable.Error()
}

// The core's error as a screen tells it apart.
func sidecarSupportReadError(err error) error {
	var refusal *sidecar.SupportRefusalError
	var remote *sidecarControlError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &refusal):
		return &sidecarReadError{id: string(refusal.Refusal), cause: err}
	case errors.Is(err, sidecar.ErrDisclosureChanged):
		return &sidecarReadError{id: sidecarDisclosureChangedId}
	case errors.As(err, &remote):
		// the daemon says a refusal as the core does: its id, then why
		if id, _, _ := strings.Cut(remote.Message, ":"); sidecarSupportIdPattern.MatchString(id) {
			return &sidecarReadError{id: id, cause: err}
		}
	}
	return err
}

var sidecarSupportIdPattern = &lazyRegexp{expression: `^[a-z]+(_[a-z]+)*$`}

func (self *sidecarSupportCoreSource) readingNow() *SidecarSupport {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.reading
}

// See sidecarSupportItemSource. A handle reads one opening of the device's
// store and no other, so once its daemon started again it has ended, and the
// page is read on a new one. The view asks whose conversation it is.
func (self *sidecarSupportCoreSource) page(ctx context.Context, cursor string, itemCount int, status string) (*sidecarSupportItemPage, error) {
	reading := self.readingNow()
	page, err := reading.readPage(ctx, cursor, itemCount, status)
	if sidecarSupportReadingEnded(err) && ctx.Err() == nil {
		renewed := self.owner.Support()
		if page, err = renewed.readPage(ctx, cursor, itemCount, status); err == nil {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if self.reading == reading {
				self.reading = renewed
			}
		}
	}
	if err != nil {
		return nil, sidecarSupportReadError(err)
	}
	return sidecarSupportItemPageOf(page), nil
}

func sidecarSupportItemPageOf(page *sidecar.SupportPage) *sidecarSupportItemPage {
	answer := &sidecarSupportItemPage{cursor: page.Cursor}
	for _, item := range page.Items {
		if item == nil || item.Stub == nil {
			continue
		}
		read := &sidecarSupportItem{
			entry:         item.Stub.Entry,
			status:        item.Stub.Status,
			fixedIn:       item.Stub.FixedIn,
			updatedMillis: item.Stub.UpdatedMillis,
		}
		for _, message := range item.Messages {
			if message == nil || message.SupportReadMessage == nil {
				continue
			}
			read.messages = append(read.messages, sidecarSupportMessage{
				seq:       int64(message.Seq),
				from:      message.From,
				tier:      string(message.Tier),
				reply:     message.Reply,
				text:      message.Text,
				atMillis:  message.Millis,
				unread:    message.Unread,
				clientRef: message.ClientRef,
				files:     sidecarSupportFilesRead(message.Files),
				bundle:    sidecarSupportBundleRead(message.Bundle),
			})
		}
		answer.items = append(answer.items, read)
	}
	for _, message := range page.Outbox {
		if message == nil {
			continue
		}
		answer.outbox = append(answer.outbox, &sidecarSupportOutboxMessage{
			clientRef:     message.ClientRef,
			entry:         message.Entry,
			stateId:       message.State,
			holdId:        string(message.Hold),
			createdMillis: message.CreatedMillis,
			text:          message.Text,
			files:         sidecarSupportFilesRead(message.Files),
			bundle:        sidecarSupportBundleRead(message.Logs),
		})
	}
	return answer
}

func sidecarSupportFilesRead(files []*sidecar.SupportPageFile) []SidecarSupportFile {
	var read []SidecarSupportFile
	for _, file := range files {
		if file != nil {
			read = append(read, SidecarSupportFile{Name: file.Name, TypeId: file.Type, ByteCount: file.Bytes})
		}
	}
	return read
}

func sidecarSupportBundleRead(bundle *sidecar.SupportPageBundle) *sidecarSupportBundleFacts {
	if bundle == nil {
		return nil
	}
	return &sidecarSupportBundleFacts{eventCount: int64(bundle.Events), byteCount: bundle.Bytes}
}

// See sidecarSupportViewSource. The stubs name every item without its text.
func (self *sidecarSupportCoreSource) counts(ctx context.Context) (SidecarSupportCounts, error) {
	client, remote, err := self.support.backend()
	if err != nil {
		return SidecarSupportCounts{}, err
	}
	var stubs []*sidecar.SupportItemStub
	if remote != nil {
		reply := &sidecarControlSupportListReply{}
		params := &sidecarControlSupportParams{Network: sidecarSupportNetwork(remote)}
		err = remote.call(ctx, sidecarControlMethodSupportList, params, false, reply)
		stubs = reply.Items
	} else {
		stubs, err = client.List(&sidecar.SupportListArgs{Scope: "member"})
	}
	if err != nil {
		return SidecarSupportCounts{}, sidecarSupportReadError(err)
	}
	return sidecarSupportCountsOf(stubs), nil
}

func sidecarSupportCountsOf(stubs []*sidecar.SupportItemStub) SidecarSupportCounts {
	counts := SidecarSupportCounts{}
	for _, stub := range stubs {
		if stub == nil {
			continue
		}
		if outboxCount := len(stub.Waiting) + len(stub.NotSent) + len(stub.Approval); 0 < outboxCount {
			// a line of the outbox, which can carry the number of the item it goes on
			// with
			counts.MessageCount += outboxCount
			continue
		}
		counts.MessageCount += stub.Messages + stub.Replies
		counts.UnreadCount += stub.UnreadReplies
		counts.sawUnread(sidecarSupportUnreadItem{entry: stub.Entry, updatedMillis: stub.UpdatedMillis, count: stub.UnreadReplies})
		switch stub.Status {
		case "received":
			counts.ReceivedCount += 1
		case "in_progress":
			counts.InProgressCount += 1
		case "fixed":
			counts.FixedCount += 1
		case "wont_fix":
			counts.NotPlannedCount += 1
		case "closed":
			counts.ClosedCount += 1
		}
	}
	return counts
}

// See sidecarSupportViewSource.
func (self *sidecarSupportCoreSource) service(ctx context.Context) (sidecarSupportService, error) {
	client, remote, err := self.support.backend()
	if err != nil {
		return sidecarSupportService{}, err
	}
	state := &sidecar.SupportStateView{}
	params := &sidecarControlSupportParams{Network: sidecarSupportNetwork(remote)}
	if remote != nil {
		err = remote.call(ctx, sidecarControlMethodSupportState, params, false, state)
	} else {
		state, err = client.State()
	}
	if err != nil {
		return sidecarSupportService{}, sidecarSupportReadError(err)
	}
	service := sidecarSupportService{
		open:     state.Open,
		reasonId: string(state.Reason),
		reached:  state.Reached,
		unasked:  state.Unasked,
		offline:  self.owner.GetState() == sidecarRemoteStateOffline,
	}
	if remote != nil {
		settings := &sidecarControlSupportSettingsView{}
		if err := remote.call(ctx, sidecarControlMethodSupportSettings, params, false, settings); err == nil {
			service.agents = SidecarSupportAgents{
				Known:     true,
				MayWrite:  settings.Agents,
				MayAttach: settings.AgentLogs,
				// an older daemon says nothing of the network's
				NetworkWriteOff:  settings.NetworkAgents != nil && !*settings.NetworkAgents,
				NetworkAttachOff: settings.NetworkLogs != nil && !*settings.NetworkLogs,
			}
		}
	} else if settings, err := client.PersonSettings(); err == nil {
		service.agents = SidecarSupportAgents{
			Known:            true,
			MayWrite:         settings.Agents,
			MayAttach:        settings.AgentLogs,
			NetworkWriteOff:  !settings.NetworkAgents,
			NetworkAttachOff: !settings.NetworkLogs,
		}
	}
	return service, ctx.Err()
}

// See sidecarSupportViewSource.
func (self *sidecarSupportCoreSource) wake(ctx context.Context) {
	answered := make(chan struct{})
	self.support.Wake(sidecarSupportWakeCallback(func() { close(answered) }))
	select {
	case <-ctx.Done():
	case <-answered:
	}
}

type sidecarSupportWakeCallback func()

func (self sidecarSupportWakeCallback) Result(result *SidecarResult, err error) {
	self()
}

// See sidecarSupportViewSource. A daemon that does not answer is asked again
// until ctx ends, and what changed meanwhile is read then.
func (self *sidecarSupportCoreSource) follow(ctx context.Context, changed sidecarSupportChanged) {
	hears := &sidecarSupportHears{changed: changed}
	keep := func(sub Sub) {
		context.AfterFunc(ctx, sub.Close)
	}
	keep(self.owner.AddDisclosuresListener(hears))
	keep(self.owner.AddEventListener(hears))
	subscribe := func(add func() (Sub, error), again func()) {
		for failureCount := 1; ctx.Err() == nil; failureCount += 1 {
			sub, err := add()
			if err == nil {
				keep(sub)
				if 1 < failureCount {
					again()
				}
				return
			}
			var refusal *sidecarControlError
			if errors.As(err, &refusal) && refusal.Code == sidecarControlCodeMethodNotFound {
				// a daemon that tells no such change
				return
			}
			reconnect := connect.NewPacedReconnect(self.support.watchRetryWait(failureCount))
			select {
			case <-ctx.Done():
			case <-reconnect.After():
			}
		}
	}
	go connect.HandleError(func() {
		subscribe(func() (Sub, error) { return self.support.AddListener(hears) }, changed.conversation)
	})
	subscribe(func() (Sub, error) { return self.support.AddStateListener(hears) }, changed.service)
}

// Support's listeners as the controller hears them: each says what to read again.
type sidecarSupportHears struct {
	changed sidecarSupportChanged
}

func (self *sidecarSupportHears) OnUpdate(updateJson string) {
	self.changed.conversation()
}

func (self *sidecarSupportHears) OnStateChanged(stateJson string) {
	self.changed.service()
}

func (self *sidecarSupportHears) DisclosuresChanged() {
	self.changed.notice()
}

func (self *sidecarSupportHears) SidecarEventReceived(event *SidecarEvent) {
	if event != nil && event.Kind == string(sidecar.SidecarEventState) {
		self.changed.service()
	}
}

// See sidecarSupportViewSource.
func (self *sidecarSupportCoreSource) notice(ctx context.Context) (*SidecarDisclosureText, error) {
	return readSidecarDisclosureText(ctx, self.owner, sidecarSupportDisclosureId)
}

// See sidecarSupportViewSource.
func (self *sidecarSupportCoreSource) openNotice(ctx context.Context, shown *SidecarDisclosureText) error {
	return sidecarSupportReadError(self.owner.OpenDisclosureShown(shown.Id, shown.TextVersion, shown.TextRevision, shown.Locale))
}

// See sidecarSupportViewSource.
func (self *sidecarSupportCoreSource) ackNotice(ctx context.Context, shown *SidecarDisclosureText) error {
	return sidecarSupportReadError(self.owner.AckDisclosureShown(shown.Id, shown.TextVersion, shown.TextRevision, shown.Locale))
}

// A message with these files, each checked as it is added.
func (self *sidecarSupportCoreSource) messageWith(root string, files []SidecarSupportFile) (*SidecarSupportMessage, error) {
	message := self.support.NewMessage()
	if len(files) == 0 {
		return message, nil
	}
	if err := message.SetFileRoot(root); err != nil {
		return nil, err
	}
	for _, file := range files {
		if err := message.AddFile(file.Name, file.Path); err != nil {
			return nil, sidecarSupportReadError(err)
		}
	}
	return message, nil
}

// See sidecarSupportViewSource.
func (self *sidecarSupportCoreSource) checkFile(ctx context.Context, root string, files []SidecarSupportFile, file SidecarSupportFile) (int64, error) {
	if _, err := self.messageWith(root, append(slices.Clone(files), file)); err != nil {
		return 0, err
	}
	place, _ := sidecarSupportFilePlace(root, file.Path)
	info, err := os.Lstat(filepath.Join(root, place))
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}

// See sidecarSupportViewSource.
func (self *sidecarSupportCoreSource) bundle(ctx context.Context, entry string) (*SidecarSupportBundle, error) {
	request, err := json.Marshal(&sidecarSupportLogsRequest{Entry: entry})
	if err != nil {
		return nil, err
	}
	bundleJson, err := self.support.Logs(string(request))
	if err != nil {
		return nil, sidecarSupportReadError(err)
	}
	document := &sidecar.SupportLogBundleDocument{}
	if err := json.Unmarshal([]byte(bundleJson), document); err != nil {
		return nil, err
	}
	if document.Header == nil {
		return nil, &sidecarReadError{}
	}
	return sidecarSupportBundleOf(document), nil
}

// The bundle as it is read: its header and each event on a line, under their own
// names.
func sidecarSupportBundleOf(document *sidecar.SupportLogBundleDocument) *SidecarSupportBundle {
	header := document.Header
	text := &strings.Builder{}
	line := func(name string, value string) {
		if value != "" {
			text.WriteString(name + ": " + value + "\n")
		}
	}
	line("version", header.Version)
	line("channel", header.Channel)
	line("os", header.Os)
	line("arch", header.Arch)
	line("harness_version", header.HarnessVersion)
	line("gateway_version", header.GatewayVersion)
	line("registry", strconv.Itoa(header.Registry))
	bundle := &SidecarSupportBundle{
		OmittedCount:  int64(header.Omitted),
		FirstAtMillis: header.First * 1000,
		LastAtMillis:  header.Last * 1000,
	}
	for _, event := range document.Events {
		if event == nil {
			continue
		}
		bundle.EventCount += 1
		text.WriteString(time.Unix(event.T, 0).UTC().Format(time.RFC3339) + "  " + event.Component + "." + event.Code)
		if event.Severity != "" {
			text.WriteString("  " + event.Severity)
		}
		names := make([]string, 0, len(event.Fields))
		for name := range event.Fields {
			names = append(names, name)
		}
		slices.Sort(names)
		for _, name := range names {
			text.WriteString("  " + name + "=" + sidecarSupportFieldText(event.Fields[name]))
		}
		text.WriteString("\n")
	}
	bundle.Text = strings.TrimSuffix(text.String(), "\n")
	return bundle
}

// One field of the bundle as its json spells it, a text with no quotes.
func sidecarSupportFieldText(value any) string {
	switch value := value.(type) {
	case string:
		return value
	case []byte:
		return hex.EncodeToString(value)
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprint(value)
	}
	return string(encoded)
}

type sidecarSupportSendAnswered struct {
	answerJson string
	err        error
}

type sidecarSupportSendWaiter chan sidecarSupportSendAnswered

func (self sidecarSupportSendWaiter) Result(answerJson string, err error) {
	self <- sidecarSupportSendAnswered{answerJson: answerJson, err: err}
}

// See sidecarSupportViewSource.
func (self *sidecarSupportCoreSource) send(ctx context.Context, message *sidecarSupportOutgoing) (*sidecarSupportSent, error) {
	outgoing, err := self.messageWith(message.fileRoot, message.files)
	if err != nil {
		// nothing was sent
		return sidecarSupportFileRefused(err), nil
	}
	outgoing.SetText(message.text)
	outgoing.SetEntry(message.entry)
	outgoing.SetLogs(message.logs)
	outgoing.SetSecretConfirmed(message.secretConfirmed)
	waiter := make(sidecarSupportSendWaiter, 1)
	outgoing.Send(waiter)
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case answered := <-waiter:
		return sidecarSupportSentOf(answered.answerJson, answered.err)
	}
}

// A file the app no longer has, or that changed since it was checked.
func sidecarSupportFileRefused(err error) *sidecarSupportSent {
	return &sidecarSupportSent{refusal: SidecarSupportRefusedFile, detail: err.Error(), secretFileIndex: -1}
}

// Send's answer. One with neither a result nor a refusal is an error: the
// message may have gone.
func sidecarSupportSentOf(answerJson string, err error) (*sidecarSupportSent, error) {
	if err != nil {
		return nil, err
	}
	answer := &sidecar.SupportSendAnswer{}
	if err := json.Unmarshal([]byte(answerJson), answer); err != nil {
		return nil, err
	}
	sent := &sidecarSupportSent{refusal: answer.Refusal, detail: answer.Detail, secretFileIndex: -1}
	if refused := answer.Refused; refused != nil {
		sent.refusal = string(refused.Code)
		sent.secretClass = refused.SecretClass
		if refused.RetryAfterMillis != nil {
			sent.retryAfter = time.Duration(*refused.RetryAfterMillis) * time.Millisecond
		}
		if refused.FileIndex != nil {
			sent.secretFileIndex = int(*refused.FileIndex)
		}
	}
	if sent.refusal != "" {
		return sent, nil
	}
	if answer.Result == nil ||
		answer.Result.Outcome != sidecar.SupportOutcomeQueued && answer.Result.Outcome != sidecar.SupportOutcomeApprovalPending {
		return nil, errors.New("support: the send answered neither a result nor a refusal")
	}
	return sent, nil
}

// See sidecarSupportViewSource.
func (self *sidecarSupportCoreSource) resend(ctx context.Context, clientRef string) (*sidecarSupportSent, error) {
	return sidecarSupportSentOf(self.support.Resend(clientRef))
}

// See sidecarSupportViewSource.
func (self *sidecarSupportCoreSource) discard(ctx context.Context, clientRef string) error {
	return sidecarSupportReadError(self.support.Discard(clientRef))
}

// See sidecarSupportViewSource.
func (self *sidecarSupportCoreSource) delete(ctx context.Context, entry string) error {
	return sidecarSupportReadError(self.support.Delete(entry))
}

// See sidecarSupportViewSource.
func (self *sidecarSupportCoreSource) eraseRecord(ctx context.Context, entry string) (*sidecarSupportErasureState, error) {
	return sidecarSupportErasureOf(self.support.EraseRecord(entry))
}

// See sidecarSupportViewSource.
func (self *sidecarSupportCoreSource) erasure(ctx context.Context, erasureId string) (*sidecarSupportErasureState, error) {
	return sidecarSupportErasureOf(self.support.EraseRecordProgress(erasureId))
}

func sidecarSupportErasureOf(erasureJson string, err error) (*sidecarSupportErasureState, error) {
	if err != nil {
		return nil, sidecarSupportReadError(err)
	}
	erasure := &sidecar.SupportRecordErasure{}
	if err := json.Unmarshal([]byte(erasureJson), erasure); err != nil {
		return nil, err
	}
	state := &sidecarSupportErasureState{
		erasureId:    erasure.ErasureId.String(),
		stateId:      SidecarSupportErasureRuns,
		entryCount:   int64(erasure.EntryCount),
		erasedCount:  int64(erasure.ErasedCount),
		teamKeepsRow: erasure.TeamKeepsRow,
	}
	switch erasure.State {
	case sidecar.SupportEraseStateDone:
		state.stateId = SidecarSupportErasureDone
	case sidecar.SupportEraseStateFailed:
		state.stateId = SidecarSupportErasureFailed
	}
	return state, nil
}

// See sidecarSupportViewSource.
func (self *sidecarSupportCoreSource) markRead(ctx context.Context, entry string, seq int64) error {
	return sidecarSupportReadError(self.readingNow().MarkRead(entry, seq))
}

// See sidecarSupportViewSource.
func (self *sidecarSupportCoreSource) setAgents(ctx context.Context, mayWrite bool, mayAttach bool) error {
	settings, err := json.Marshal(&sidecar.SupportPersonKey{Agents: mayWrite, AgentLogs: mayAttach})
	if err != nil {
		return err
	}
	return sidecarSupportReadError(self.support.SetSettings(string(settings)))
}
