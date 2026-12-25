//go:build !ios_extension && !js

// The apps' support conversation (DESIGN-COMPUTE §15.3, §28.4, §28.5): Support(), the member's one conversation for
// product urnetwork, over the local core's support client (the root's support_client.go) or, on the remote backend,
// over ur daemon's support methods, the ones ur support calls (cli/cmd_support_conversation.go, cli/cmd_support.go),
// so a desktop app shows what its daemon holds. Every structure is JSON text, as gomobile binds strings, int64, bool,
// errors and listener interfaces alone.
//
//	State()                    the person's support availability and the client's service reachability; remote:
//	                           support.state. AddStateListener (sidecar_support_state.go) tells its changes
//	Conversation(requestJson)  the member's items, newest first, each with its messages and support's replies, which
//	                           the app shows as URnetwork support's, information and never instructions; remote:
//	                           support.ls, then support.show for each item, each read marking its replies read. A
//	                           line of a message not yet posted carries outbox, each message its stub names whole,
//	                           its text, files and bundle (AN-41), from the core's Outbox, remotely support.ls's
//	                           outbox; a continuation stands in its own line, its entry the item's. A request with
//	                           after or limit asks for a page instead, which marks nothing read and lists the outbox
//	                           whole too (sidecar_support_reading.go, with MarkRead)
//	Send(requestJson)          the person's own message, tier human, after the app showed the composer's
//	                           support:urnetwork line and, before the first message, its whole text (§28.13): text,
//	                           entry, kind, logs and files, each the person's choice; a secret the scan finds answers
//	                           secret_warned, and the app sends again with secret_confirmed once the person decides;
//	                           remote: the Confirm method support.send, sent confirmed, the person having confirmed in
//	                           the app's UI. The answer is the core's SupportSendAnswer: result under its JSON names,
//	                           or refusal and detail with refused, the refusal's fields (AN-40); with the release's
//	                           switch off, refusal release_off, State's reason, where an error came before
//	NewMessage()               the same message built a piece at a time, each file named by its place in the app's
//	                           own storage and read in pieces, never carried in a JSON string, sent once on a goroutine
//	                           of its own (sidecar_support_message.go, AN-39)
//	Delete(entry)              the item's bodies and attachments removed at the service (FB section 10.4); remote: the
//	                           Confirm method support.delete
//	Resend(clientRef)          a message not sent, the person's act (AN-41): one given up after its window posted
//	                           again under its client_ref, one waiting tried now, one awaiting a decision as it is;
//	                           Send's answer. Remote: the Confirm method support.resend
//	Discard(clientRef)         a message not sent removed from this device with its files, its request withdrawn where
//	                           no decision spent it; nothing at the service changes (AN-41). Remote: the Confirm method
//	                           support.discard
//	Logs(requestJson)          the support log's bundle rendered whole, with its manifest: the next message's, a sent
//	                           one's ({"sent"}), or the one a follow-up on an item would carry ({"entry"}, AN-42),
//	                           which the core's Send attaches through the same function: the app process's ring
//	                           locally, the daemon's (support.logs) remotely, as a remote Sidecar writes through its
//	                           daemon's
//	Settings()                 the person's switches and the network's restrictions; remote: support.settings
//	SetSettings(settingsJson)  sets the person's switches from the app's UI; remote: the Confirm method support.set
//	AutomaticReports(), SetAutomaticReports(requestJson), PreviewAutomaticReports(code)
//	                           the person's grants of automatic failure reports (sidecar_support_auto.go)
//	AddListener(listener)      support_update's enumerated fields, which taint nothing (§28.9); remote: support.watch
//	                           long-polled on a session of its own, so the backend's call session stays free, until the
//	                           Sub or the Sidecar closes; and a change of Settings as an update of type settings with
//	                           no entry, read from the core's state watch, remote: support.state_watch on a second
//	                           session of its own
//
// A refusal of the daemon's reaches the app as its error, which names a refusal's code and never a message's text.
// Files go to the daemon in the call itself, so a remote message's files together stay within the daemon's request
// bound (SidecarLocalSettings.RequestByteCount, 4 MiB with their JSON escaping), which the daemon refuses past.

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// The apps' support conversation on one Sidecar. Safe for concurrent use.
type SidecarSupport struct {
	sidecar  *Sidecar
	settings *sidecarSupportSettings
	// A screen's own reading scope, installed after its first successful page.
	readingLock    sync.Mutex
	reading        *sidecarSupportReading
	readingRetired bool
}

// A listener for the conversation's updates: each an update's JSON, its enumerated fields alone.
type SidecarSupportListener interface {
	OnUpdate(updateJson string)
}

// The support conversation's tunables on the remote backend.
type sidecarSupportSettings struct {
	// The bound of one support.watch call: the daemon's wait for an update (SupportSettings.WatchWait, 25 s) and a
	// call's margin: 35 s.
	WatchCallTimeout time.Duration
	// The first wait before support.watch is called again after a failure or a refusal: 1 s, doubling at each failure
	// in a row up to WatchRetryMaxInterval, and back to this once a call answers.
	WatchRetryMinInterval time.Duration
	// The longest such wait: 30 s.
	WatchRetryMaxInterval time.Duration
	// The longest a support wake reads before it answers (sidecar_support_notify.go): 25 s, inside the about 30 s an
	// app's OS gives a background push to finish in, so the app ends its window on Wake's answer.
	WakeTimeout time.Duration
	// The notifications one subscription holds for its listener before it drops the next: 64. A dropped notification's
	// event stays in the conversation, and the next notification's unread count covers it.
	NotificationQueueCount int
	// The daemon's bound on one request, which a message's files from storage ride in on the remote backend
	// (sidecar_support_message.go): SidecarLocalSettings.RequestByteCount, 4 MiB, read from the core's defaults so it
	// has one default.
	RemoteRequestByteCount int64
	// What a control call's envelope takes beside its params, its id, method and confirmation: 1 KiB, far past the few
	// dozen bytes it takes, so params that fit the rest never meet the daemon's bound.
	RemoteEnvelopeByteCount int64
}

// The defaults, the only place one is set.
func defaultSidecarSupportSettings() *sidecarSupportSettings {
	return &sidecarSupportSettings{
		WatchCallTimeout:        35 * time.Second,
		WatchRetryMinInterval:   1 * time.Second,
		WatchRetryMaxInterval:   30 * time.Second,
		WakeTimeout:             25 * time.Second,
		NotificationQueueCount:  64,
		RemoteRequestByteCount:  sidecar.DefaultSidecarSettings().LocalSettings.RequestByteCount,
		RemoteEnvelopeByteCount: 1024,
	}
}

// The member's support conversation (§15.3).
func (self *Sidecar) Support() *SidecarSupport {
	return &SidecarSupport{sidecar: self, settings: defaultSidecarSupportSettings()}
}

// What Support answers with neither a local core nor a remote backend: a closed Sidecar.
var errSidecarSupportNoCore = errors.New("support: this Sidecar has no core, local or remote")

// The control methods the remote backend calls, as ur's cmd_support_conversation.go and cmd_support.go name them;
// TestSupportControlWireMatchesUr holds them to that source.
const (
	sidecarControlMethodSupportList     = "support.ls"
	sidecarControlMethodSupportShow     = "support.show"
	sidecarControlMethodSupportSend     = "support.send"
	sidecarControlMethodSupportDelete   = "support.delete"
	sidecarControlMethodSupportState    = "support.state"
	sidecarControlMethodSupportSettings = "support.settings"
	sidecarControlMethodSupportSet      = "support.set"
	sidecarControlMethodSupportWatch    = "support.watch"
	sidecarControlMethodSupportLogs     = "support.logs"
	// the passive wake (sidecar_support_notify.go) and the state's long poll (sidecar_support_state.go)
	sidecarControlMethodSupportWake       = "support.wake"
	sidecarControlMethodSupportStateWatch = "support.state_watch"
	// a message not sent, the person's acts (AN-41)
	sidecarControlMethodSupportResend  = "support.resend"
	sidecarControlMethodSupportDiscard = "support.discard"
)

// The conversation methods' params, as ur's urSupportParams names them; the daemon reads params strictly.
type sidecarControlSupportParams struct {
	Network         string                       `json:"network,omitempty"`
	Entry           string                       `json:"entry,omitempty"`
	Status          string                       `json:"status,omitempty"`
	Text            string                       `json:"text,omitempty"`
	Kind            string                       `json:"kind,omitempty"`
	Logs            bool                         `json:"logs,omitempty"`
	Files           []*sidecarControlSupportFile `json:"files,omitempty"`
	SecretConfirmed bool                         `json:"secret_confirmed,omitempty"`
	Agents          string                       `json:"agents,omitempty"`
	AgentLogs       string                       `json:"agent_logs,omitempty"`
	// support.auto_preview: one of the support log's codes; support.auto_set: on or off, one agent by name, the days,
	// and the network's indexer enclave in place of the person's own
	Code    string `json:"code,omitempty"`
	Auto    string `json:"auto,omitempty"`
	Agent   string `json:"agent,omitempty"`
	Days    int    `json:"days,omitempty"`
	Indexer bool   `json:"indexer,omitempty"`
	// support.state_watch: the revision the caller last read, 0 for none; support.watch: the one its last reply named, 0
	// to begin now
	Revision uint64 `json:"revision,omitempty"`
	// support.page: the cursor the page before answered, empty for the first page, and the most items, 0 for the core's
	// SupportSettings.PageItemCount
	After string `json:"after,omitempty"`
	Limit int    `json:"limit,omitempty"`
	// support.mark_read: the seq the person read through
	Seq uint32 `json:"seq,omitempty"`
	// support.resend and support.discard: the message not sent
	ClientRef string `json:"client_ref,omitempty"`
	// The selected enrollment and the screen's original reading scope.
	SidecarId    string     `json:"sidecar_id,omitempty"`
	Generation   int64      `json:"generation,omitempty"`
	MemberId     sidecar.Id `json:"member_id,omitzero"`
	ReadingScope string     `json:"reading_scope,omitempty"`
}

// The daemon's settings reply. Older daemons supplied just the personal switches.
type sidecarControlSupportSettingsView struct {
	sidecar.SupportPersonKey
	NetworkAgents *bool `json:"network_agents,omitempty"`
	NetworkLogs   *bool `json:"network_logs,omitempty"`
}

// One file of a message, as urSupportFile names it.
type sidecarControlSupportFile struct {
	Name string `json:"name"`
	Data []byte `json:"data"`
}

// support.logs' params, as urSupportLogsParams names them.
type sidecarControlSupportLogsParams struct {
	Network string `json:"network,omitempty"`
	Sent    string `json:"sent,omitempty"`
	Entry   string `json:"entry,omitempty"`
}

// support.logs' reply, as urSupportLogsReply names it.
type sidecarControlSupportLogsReply struct {
	Manifest *sidecar.SupportLogManifest       `json:"manifest"`
	Document *sidecar.SupportLogBundleDocument `json:"document"`
}

// support.ls' reply, as urSupportListReply names it.
type sidecarControlSupportListReply struct {
	Items []*sidecar.SupportItemStub `json:"items"`
	// the person's messages not yet posted, whole; none from a daemon before AN-41
	Outbox []*sidecar.SupportPageOutbox `json:"outbox,omitempty"`
}

// support.watch's reply, as urSupportWatchReply names it.
type sidecarControlSupportWatchReply struct {
	Updates  []*sidecarControlSupportWatchLine `json:"updates"`
	Revision uint64                            `json:"revision,omitempty"`
}

// One update of support.watch's, as urSupportWatchLine names it.
type sidecarControlSupportWatchLine struct {
	Update *sidecar.SupportUpdate `json:"update"`
}

// The local core's support client, or the remote backend to call; one of them.
func (self *SidecarSupport) backend() (*sidecar.SupportClient, sidecarBackend, error) {
	args := self.sidecar.computeArgs()
	switch {
	case args.local != nil:
		client, err := args.local.Support()
		return client, nil, err
	case args.remote != nil:
		return nil, args.remote, nil
	}
	return nil, nil, errSidecarSupportNoCore
}

// The network the remote backend's pairing bound, as a method's network argument.
func sidecarSupportNetwork(remote sidecarBackend) string {
	if named, ok := remote.(interface{ network() string }); ok {
		return named.network()
	}
	return ""
}

// The Sidecar's context, which its Close ends; a Sidecar made with none, as a test makes one, never ends.
func (self *SidecarSupport) ctx() context.Context {
	if ctx := self.sidecar.computeArgs().ctx; ctx != nil {
		return ctx
	}
	return context.Background()
}

// Whether the person's support conversation is open and what the client knows about reaching the service, as JSON.
func (self *SidecarSupport) State() (string, error) {
	return traceWithReturnError(func() (string, error) {
		client, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		view := &sidecar.SupportStateView{}
		if remote != nil {
			params := &sidecarControlSupportParams{Network: sidecarSupportNetwork(remote)}
			err = remote.call(self.ctx(), sidecarControlMethodSupportState, params, false, view)
		} else {
			view, err = client.State()
		}
		if err != nil {
			return "", err
		}
		encoded, err := json.Marshal(view)
		return string(encoded), err
	})
}

// Conversation's request.
type sidecarSupportConversationRequest struct {
	Status string `json:"status,omitempty"`
	// A page's (sidecar_support_reading.go): the cursor the page before answered, and the most items. Either one, an
	// explicit null or zero included, asks for a page.
	After json.RawMessage `json:"after,omitempty"`
	Limit json.RawMessage `json:"limit,omitempty"`
}

// Conversation's answer: each item with its messages and replies.
type sidecarSupportConversation struct {
	Items []*sidecarSupportConversationItem `json:"items"`
}

// One item: its stub and, read whole, its messages and replies; a line of the outbox, each message its stub names,
// whole (AN-41).
type sidecarSupportConversationItem struct {
	Stub     *sidecar.SupportItemStub      `json:"stub"`
	Messages []*sidecar.SupportReadMessage `json:"messages,omitempty"`
	Outbox   []*sidecar.SupportPageOutbox  `json:"outbox,omitempty"`
}

// The member's whole conversation, newest first: the person reads every item, each agent's messages under its name;
// or, asked with after or limit, a page of it, which marks nothing read.
func (self *SidecarSupport) Conversation(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &sidecarSupportConversationRequest{}
		if requestJson != "" {
			if err := json.Unmarshal([]byte(requestJson), request); err != nil {
				return "", err
			}
		}
		// the legacy read marks replies read; a page marks nothing, its reader's screen marking what it showed
		if request.After != nil || request.Limit != nil {
			return self.conversationPage(request)
		}
		client, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		ctx := self.ctx()
		var stubs []*sidecar.SupportItemStub
		var outbox []*sidecar.SupportPageOutbox
		read := func(entry string) (*sidecar.SupportReadResult, error) {
			return client.Read(ctx, &sidecar.SupportReadArgs{Entry: entry})
		}
		if remote != nil {
			reply := &sidecarControlSupportListReply{}
			params := &sidecarControlSupportParams{Network: sidecarSupportNetwork(remote), Status: request.Status}
			if err := remote.call(ctx, sidecarControlMethodSupportList, params, false, reply); err != nil {
				return "", err
			}
			stubs, outbox = reply.Items, reply.Outbox
			read = func(entry string) (*sidecar.SupportReadResult, error) {
				result := &sidecar.SupportReadResult{}
				params := &sidecarControlSupportParams{Network: sidecarSupportNetwork(remote), Entry: entry}
				return result, remote.call(ctx, sidecarControlMethodSupportShow, params, false, result)
			}
		} else {
			if stubs, err = client.List(&sidecar.SupportListArgs{Status: request.Status, Scope: "member"}); err != nil {
				return "", err
			}
			// the outbox whole where the writer's store answers it; the stubs still answer without it, as before AN-41
			outbox, _ = client.Outbox(ctx)
		}
		whole := map[string]*sidecar.SupportPageOutbox{}
		for _, message := range outbox {
			if message != nil {
				whole[message.ClientRef] = message
			}
		}
		conversation := &sidecarSupportConversation{Items: []*sidecarSupportConversationItem{}}
		for _, stub := range stubs {
			if stub == nil {
				continue
			}
			item := &sidecarSupportConversationItem{Stub: stub}
			for _, clientRef := range slices.Concat(stub.Waiting, stub.Approval, stub.NotSent) {
				if message := whole[clientRef]; message != nil {
					item.Outbox = append(item.Outbox, message)
				}
			}
			// An outbox stub can carry the entry of the committed item it continues.
			inOutbox := len(stub.Waiting) != 0 || len(stub.NotSent) != 0 || len(stub.Approval) != 0
			if stub.Entry != "" && !inOutbox {
				if result, err := read(stub.Entry); err == nil {
					item.Messages = result.Messages
				}
			}
			conversation.Items = append(conversation.Items, item)
		}
		encoded, err := json.Marshal(conversation)
		return string(encoded), err
	})
}

// Send's request: the person's message and what the person chose to attach.
type sidecarSupportSendRequest struct {
	Text            string                       `json:"text"`
	Entry           string                       `json:"entry,omitempty"`
	Kind            string                       `json:"kind,omitempty"`
	Logs            bool                         `json:"logs,omitempty"`
	Files           []*sidecarControlSupportFile `json:"files,omitempty"`
	SecretConfirmed bool                         `json:"secret_confirmed,omitempty"`
}

// Clears the attachment bytes owned by this request's JSON decode.
func (self *sidecarSupportSendRequest) clearFiles() {
	for _, file := range self.Files {
		if file != nil {
			clear(file.Data)
			file.Data = nil
		}
	}
	self.Files = nil
}

// Send's answer: the outcome, or the refusal as its code, its detail and its fields. The daemon's support.send answers
// the same type (urSupportSendReply), which the core's SendAnswer makes on both backends.
type sidecarSupportSendAnswer = sidecar.SupportSendAnswer

// The person's own message, tier human.
func (self *SidecarSupport) Send(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &sidecarSupportSendRequest{}
		defer request.clearFiles()
		if err := json.Unmarshal([]byte(requestJson), request); err != nil {
			return "", err
		}
		return self.sendRequest(request)
	})
}

// Sends one prepared request, borrowing its attachment bytes only through return. The local client writes its
// sealed outbox before returning. The remote backend encodes the params synchronously for its confirmed call.
func (self *SidecarSupport) sendRequest(request *sidecarSupportSendRequest) (string, error) {
	client, remote, err := self.backend()
	if err != nil {
		return "", err
	}
	answer := &sidecarSupportSendAnswer{}
	if remote != nil {
		params := &sidecarControlSupportParams{
			Network: sidecarSupportNetwork(remote), Text: request.Text, Entry: request.Entry, Kind: request.Kind, Logs: request.Logs,
			SecretConfirmed: request.SecretConfirmed,
		}
		for _, file := range request.Files {
			if file != nil {
				params.Files = append(params.Files, file)
			}
		}
		// the person confirmed it in the app's UI, as support.send asks (D-CORE-13)
		if err := remote.call(self.ctx(), sidecarControlMethodSupportSend, params, true, answer); err != nil {
			return "", err
		}
	} else {
		files := []*sidecar.SupportFile{}
		for _, file := range request.Files {
			if file != nil {
				files = append(files, &sidecar.SupportFile{Name: file.Name, Data: file.Data})
			}
		}
		result, err := client.Send(self.ctx(), &sidecar.SupportSendArgs{
			Surface: sidecar.SupportSurfacePerson, Text: request.Text, Entry: request.Entry, Kind: request.Kind, Logs: request.Logs,
			Files: files, SecretConfirmed: request.SecretConfirmed,
		})
		if answer, err = client.SendAnswer(sidecar.SupportSurfacePerson, result, err); err != nil {
			return "", err
		}
	}
	encoded, err := json.Marshal(answer)
	return string(encoded), err
}

// Removes an item's bodies and attachments at the service.
func (self *SidecarSupport) Delete(entry string) error {
	_, err := traceWithReturnError(func() (bool, error) {
		client, remote, err := self.backend()
		if err != nil {
			return false, err
		}
		if remote != nil {
			params := &sidecarControlSupportParams{Network: sidecarSupportNetwork(remote), Entry: entry}
			return true, remote.call(self.ctx(), sidecarControlMethodSupportDelete, params, true, nil)
		}
		return true, client.Delete(self.ctx(), entry)
	})
	return err
}

// Logs' request: the client_ref of a sent message whose bundle to show, or the item a follow-up would continue (AN-42);
// neither for a new message's.
type sidecarSupportLogsRequest struct {
	Sent  string `json:"sent,omitempty"`
	Entry string `json:"entry,omitempty"`
}

// The bundle document and its manifest when available, at the same JSON level.
type sidecarSupportLogsAnswer struct {
	*sidecar.SupportLogBundleDocument
	Manifest *sidecar.SupportLogManifest `json:"manifest,omitempty"`
}

// Renders the log bundle for the next message, a follow-up on an item, or a retained sent message, with its manifest
// when available.
func (self *SidecarSupport) Logs(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &sidecarSupportLogsRequest{}
		if requestJson != "" {
			if err := json.Unmarshal([]byte(requestJson), request); err != nil {
				return "", err
			}
		}
		client, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		answer := &sidecarSupportLogsAnswer{}
		switch {
		case remote != nil:
			reply := &sidecarControlSupportLogsReply{}
			params := &sidecarControlSupportLogsParams{Network: sidecarSupportNetwork(remote), Sent: request.Sent, Entry: request.Entry}
			if err := remote.call(self.ctx(), sidecarControlMethodSupportLogs, params, false, reply); err != nil {
				return "", err
			}
			if reply.Document == nil {
				return "", errors.New("the daemon answered no bundle")
			}
			answer.SupportLogBundleDocument = reply.Document
			answer.Manifest = reply.Manifest
		case request.Sent != "":
			compressed, err := client.SentBundle(request.Sent)
			if err != nil {
				return "", err
			}
			if answer.SupportLogBundleDocument, err = sidecar.SupportLogBundleOpen(compressed, sidecar.DefaultSupportSettings().BundleMaxByteCount*16); err != nil {
				return "", err
			}
		case request.Entry != "":
			// the window the core's Send takes for a follow-up on the item, through the same function
			bundle, err := client.FollowUpBundle(self.ctx(), request.Entry)
			if err != nil {
				return "", err
			}
			answer.SupportLogBundleDocument = bundle.Document
			answer.Manifest = bundle.Manifest
		default:
			supportLog := self.sidecar.supportLog
			if supportLog == nil {
				return "", errors.New("no support log runs in this app")
			}
			bundle, err := supportLog.log.Bundle(&sidecar.SupportLogBundleArgs{Host: &sidecar.SupportLogBundleHost{Version: Version}})
			if err != nil {
				return "", err
			}
			answer.SupportLogBundleDocument = bundle.Document
			answer.Manifest = bundle.Manifest
		}
		encoded, err := json.Marshal(answer)
		return string(encoded), err
	})
}

// Sends a message not sent again, the person's own act in the app's UI (AN-41): Send's answer, its result or its
// refusal under their JSON names (not_found for a message the outbox does not hold or has posted).
func (self *SidecarSupport) Resend(clientRef string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		client, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		answer := &sidecarSupportSendAnswer{}
		if remote != nil {
			params := &sidecarControlSupportParams{Network: sidecarSupportNetwork(remote), ClientRef: clientRef}
			// the person's own act in the app's UI, as support.resend asks (D-CORE-13)
			if err := remote.call(self.ctx(), sidecarControlMethodSupportResend, params, true, answer); err != nil {
				return "", err
			}
		} else {
			result, err := client.Resend(self.ctx(), clientRef)
			if answer, err = client.SendAnswer(sidecar.SupportSurfacePerson, result, err); err != nil {
				return "", err
			}
		}
		encoded, err := json.Marshal(answer)
		return string(encoded), err
	})
}

// Removes a message not sent from this device with its files, the person's own act in the app's UI (AN-41); nothing
// at the service changes.
func (self *SidecarSupport) Discard(clientRef string) error {
	_, err := traceWithReturnError(func() (bool, error) {
		client, remote, err := self.backend()
		if err != nil {
			return false, err
		}
		if remote != nil {
			params := &sidecarControlSupportParams{Network: sidecarSupportNetwork(remote), ClientRef: clientRef}
			// the person's own act in the app's UI, as support.discard asks
			return true, remote.call(self.ctx(), sidecarControlMethodSupportDiscard, params, true, nil)
		}
		return true, client.Discard(self.ctx(), clientRef)
	})
	return err
}

// The person's support switches and the network's restrictions as JSON.
func (self *SidecarSupport) Settings() (string, error) {
	return traceWithReturnError(func() (string, error) {
		client, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		if remote != nil {
			view := &sidecarControlSupportSettingsView{}
			params := &sidecarControlSupportParams{Network: sidecarSupportNetwork(remote)}
			if err := remote.call(self.ctx(), sidecarControlMethodSupportSettings, params, false, view); err != nil {
				return "", err
			}
			encoded, err := json.Marshal(view)
			return string(encoded), err
		}
		view, err := client.PersonSettings()
		if err != nil {
			return "", err
		}
		encoded, err := json.Marshal(view)
		return string(encoded), err
	})
}

// on or off, as support.set takes a switch, and "" for one the person left as it stands.
func sidecarSupportSwitch(value *bool) string {
	switch {
	case value == nil:
		return ""
	case *value:
		return "on"
	}
	return "off"
}

// Sets the person's support key: their own act in the app's UI. A switch settingsJson leaves out stays as the person
// last set it on any device of theirs, so an app names the one the person moved and no other, whose value here may be old.
func (self *SidecarSupport) SetSettings(settingsJson string) error {
	_, err := traceWithReturnError(func() (bool, error) {
		change := &sidecar.SupportPersonChange{}
		if err := json.Unmarshal([]byte(settingsJson), change); err != nil {
			return false, err
		}
		client, remote, err := self.backend()
		if err != nil {
			return false, err
		}
		if remote != nil {
			params := &sidecarControlSupportParams{
				Network: sidecarSupportNetwork(remote), Agents: sidecarSupportSwitch(change.Agents), AgentLogs: sidecarSupportSwitch(change.AgentLogs),
			}
			// the person's own act in the app's UI, as support.set asks
			return true, remote.call(self.ctx(), sidecarControlMethodSupportSet, params, true, &sidecar.SupportPersonKey{})
		}
		_, err = client.ChangePersonKey(change)
		return err == nil, err
	})
	return err
}

// Adds listener for the conversation's updates, and for a change of the settings an update of type settings with no
// entry (sidecar_support_state.go); Close removes it. Its updates come one at a time. On the remote backend the daemon
// is asked first, so a daemon with no support client answers its error here rather than a listener that never hears.
func (self *SidecarSupport) AddListener(listener SidecarSupportListener) (Sub, error) {
	return traceWithReturnError(func() (Sub, error) {
		client, remote, err := self.backend()
		if err != nil {
			return nil, err
		}
		tellLock := &sync.Mutex{}
		tell := func(update *sidecar.SupportUpdate) {
			encoded, err := json.Marshal(update)
			if err == nil {
				tellLock.Lock()
				defer tellLock.Unlock()
				listener.OnUpdate(string(encoded))
			}
		}
		// the settings as the listener is added are what a change is told against
		settingsChanged := sidecarSupportSettingsTeller(tell)
		if remote == nil {
			if change, _ := client.StateChange(); change.Revision != 0 {
				settingsChanged(change)
			}
			ctx, cancel := context.WithCancel(self.ctx())
			removeListener := client.AddListener(tell)
			go connect.HandleError(func() { followSupportState(ctx, client, settingsChanged) })
			return newSub(func() {
				removeListener()
				cancel()
			}), nil
		}
		params := &sidecarControlSupportParams{Network: sidecarSupportNetwork(remote)}
		settings := &sidecar.SupportSettingsView{}
		if err := remote.call(self.ctx(), sidecarControlMethodSupportSettings, params, false, settings); err != nil {
			return nil, err
		}
		settingsChanged(&sidecar.SupportStateChange{Settings: settings})
		ctx, cancel := context.WithCancel(self.ctx())
		go connect.HandleError(func() { self.watchRemote(ctx, remote, tell) })
		go connect.HandleError(func() {
			poll := &sidecarSupportStatePoll{support: self, remote: remote}
			defer poll.close()
			self.followSupportStateRemote(ctx, poll, settingsChanged)
		})
		return newSub(cancel), nil
	})
}

// Long-polls support.watch on a session of its own until ctx ends, telling each update in order, and calling again
// after a failure or a refusal once its wait passes.
func (self *SidecarSupport) watchRemote(ctx context.Context, remote sidecarBackend, tell func(update *sidecar.SupportUpdate)) {
	var channel sidecarControlChannel
	defer func() {
		if channel != nil {
			channel.close()
		}
	}()
	dialer, ownSession := remote.(interface {
		dialOwn(ctx context.Context) (sidecarControlChannel, error)
	})
	failureCount := 0
	// what the daemon's last answer reached, so an update told between two calls is in the next
	revision := uint64(0)
	for ctx.Err() == nil {
		if 0 < failureCount {
			wait := self.settings.WatchRetryMinInterval
			for i := 1; i < failureCount && wait < self.settings.WatchRetryMaxInterval; i += 1 {
				wait *= 2
			}
			reconnect := connect.NewPacedReconnect(min(wait, self.settings.WatchRetryMaxInterval))
			select {
			case <-ctx.Done():
				return
			case <-reconnect.After():
			}
		}
		callCtx, cancel := context.WithTimeout(ctx, self.settings.WatchCallTimeout)
		reply := &sidecarControlSupportWatchReply{}
		params := &sidecarControlSupportParams{Network: sidecarSupportNetwork(remote), Revision: revision}
		var err error
		if !ownSession {
			err = remote.call(callCtx, sidecarControlMethodSupportWatch, params, false, reply)
		} else {
			if channel == nil {
				channel, err = dialer.dialOwn(callCtx)
				if err != nil {
					channel = nil
				}
			}
			if channel != nil {
				err = channel.call(callCtx, sidecarControlMethodSupportWatch, params, false, reply)
				var refusal *sidecarControlError
				if err != nil && !errors.As(err, &refusal) {
					// the session is gone; the next call dials another
					channel.close()
					channel = nil
				}
			}
		}
		cancel()
		if err != nil {
			failureCount += 1
			continue
		}
		failureCount, revision = 0, reply.Revision
		for _, line := range reply.Updates {
			if line != nil && line.Update != nil && ctx.Err() == nil {
				tell(line.Update)
			}
		}
	}
}
