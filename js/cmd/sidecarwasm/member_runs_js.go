//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

// QD-2208. The full member's local run picker and cards. Only the verified
// Sidecar can determine the sender, review, recipient and prompt authority.
package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/sidecar"
)

// A new device or enrollment of the same person retires this component.
type pageRunIdentity struct {
	network, member, device sidecar.Id
	generation              int64
}

// Keep only a fingerprint of the row that was shown. One view is consumed
// even when a mutation's outcome is unknown.
type pageRunReview struct {
	viewId string
	rows   map[string][sha256.Size]byte
	busy   bool
}

// One browser frame, with independent reads for offers and run cards.
type pageAttachedRuns struct {
	ctx     context.Context
	cancel  context.CancelFunc
	current func() (pageRunIdentity, bool)
	clock   sidecar.Clock
	// A shorter host freshness limit also applies through the signed offer’s Closed field.
	offerStale    time.Duration
	local         func(context.Context, string, json.RawMessage) (json.RawMessage, error)
	stateLock     sync.Mutex
	owner         pageRunIdentity
	offers, cards pageRunReview
}

// Reopen the signed replica's current view on both sides of every call.
func newPageAttachedRuns(network *pageNetwork) *pageAttachedRuns {
	ctx, cancel := context.WithCancel(network.ctx)
	var clock sidecar.Clock = sidecar.RealClock{}
	if network.settings != nil && network.settings.Clock != nil {
		clock = network.settings.Clock
	}
	return &pageAttachedRuns{ctx: ctx, cancel: cancel, clock: clock,
		offerStale: sidecar.DefaultAttachedHarnessSettings().OfferStale,
		local:      network.local.AttachedRunAsPerson,
		current:    func() (pageRunIdentity, bool) { return network.currentMember(ctx) },
	}
}

// The full member device's identity on the signed replica's current view, false for a burner, a read-only browser or
// one that is not admitted.
func (self *pageNetwork) currentMember(ctx context.Context) (pageRunIdentity, bool) {
	if ctx.Err() != nil || self.ephemeral || !self.memberDevice || self.Ready(ctx) != nil {
		return pageRunIdentity{}, false
	}
	replica, _, err := self.standingReplica()
	if err != nil {
		return pageRunIdentity{}, false
	}
	identity := self.local.Identity()
	own := self.admittedMember(replica.State())
	after := self.local.Identity()
	if identity == nil || after == nil || identity.NetworkId != self.networkId ||
		identity.NetworkId != after.NetworkId || identity.SidecarId != after.SidecarId || identity.Generation != after.Generation ||
		!pageActsAsMember(own) {
		return pageRunIdentity{}, false
	}
	return pageRunIdentity{network: identity.NetworkId, member: own.MemberId, device: identity.SidecarId, generation: identity.Generation}, true
}

// This browser's identity once it is enrolled as a full member device, admitted or not yet: what it needs for getting
// there. False for a burner, for a browser that was admitted to read only, and for one that is locked or revoked.
func (self *pageNetwork) enrolledMember(ctx context.Context) (pageRunIdentity, bool) {
	if ctx.Err() != nil || self.ephemeral || !self.memberDevice || self.Ready(ctx) != nil {
		return pageRunIdentity{}, false
	}
	identity, status := self.local.Identity(), self.local.Status()
	if identity == nil || identity.NetworkId != self.networkId ||
		status.State != sidecar.SidecarStateOnline && status.State != sidecar.SidecarStateOffline {
		return pageRunIdentity{}, false
	}
	if replica, _, err := self.standingReplica(); err == nil {
		if own := self.admittedMember(replica.State()); own != nil && !pageActsAsMember(own) {
			return pageRunIdentity{}, false
		}
	}
	return pageRunIdentity{network: identity.NetworkId, member: self.memberId, device: identity.SidecarId, generation: identity.Generation}, true
}

// Whose browser this was until it was out of the network, while it still keeps the network's storage: for the page
// that exports that storage alone (sdk's sidecar_storage_signed_out.go).
func (self *pageNetwork) removedMember(ctx context.Context) (pageRunIdentity, bool) {
	if ctx.Err() != nil || self.Ready(ctx) != nil || !self.keepsSignedOutStorage() {
		return pageRunIdentity{}, false
	}
	identity := self.local.Identity()
	if identity == nil || identity.NetworkId != self.networkId {
		return pageRunIdentity{}, false
	}
	return pageRunIdentity{network: identity.NetworkId, member: self.memberId, device: identity.SidecarId, generation: identity.Generation}, true
}

// Who may export the storage that this browser keeps: the admitted member, and the one it was removed from.
func (self *pageNetwork) exportingMember(ctx context.Context) (pageRunIdentity, bool) {
	if identity, admitted := self.currentMember(ctx); admitted {
		return identity, true
	}
	return self.removedMember(ctx)
}

// Whose browser this is once the server told its core that the network was deleted, and until the Worker ends: the erase
// takes the core's own word of it away. Nothing of the network is read by it.
func (self *pageNetwork) deletedMember(ctx context.Context) (pageRunIdentity, bool) {
	if ctx.Err() != nil || self.ephemeral || !self.memberDevice || self.Ready(ctx) != nil || !self.isDeleted() {
		return pageRunIdentity{}, false
	}
	return pageRunIdentity{network: self.networkId, member: self.memberId}, true
}

// Closing the frame drops both one-use selections and cancels in-flight reads.
func (self *pageAttachedRuns) close() {
	self.cancel()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.offers = pageRunReview{}
	self.cards = pageRunReview{}
}

// Bind on first admission. There is no automatic handover on reenrollment.
func (self *pageAttachedRuns) admitted(member sidecar.Id) bool {
	now, ok := self.current()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.ctx.Err() != nil || !ok || member == (sidecar.Id{}) || now.member != member ||
		now.network == (sidecar.Id{}) || now.device == (sidecar.Id{}) ||
		self.owner != (pageRunIdentity{}) && now != self.owner {
		self.cancel()
		return false
	}
	self.owner = now
	return true
}

// Only the fields rendered in T19–T22 may cross the key origin. In
// particular the native file path, model route and future backend fields
// remain private.
type pageRunOffer struct {
	Id         string             `json:"id"`
	Model      string             `json:"model"`
	Binary     string             `json:"binary"`
	Harness    string             `json:"harness"`
	Device     string             `json:"device"`
	Session    string             `json:"session"`
	Project    string             `json:"project"`
	Permission string             `json:"permission"`
	Effort     string             `json:"effort"`
	WhenBusy   string             `json:"when_busy"`
	Busy       bool               `json:"busy"`
	Closed     bool               `json:"closed"`
	UpdatedMs  int64              `json:"updated_ms"`
	Disclosure *pageRunDisclosure `json:"disclosure,omitempty"`
}

// The whole reviewed notice, including the current personal acknowledgement.
type pageRunDisclosure struct {
	Id           string `json:"id"`
	Version      uint32 `json:"version"`
	Locale       string `json:"locale"`
	Revision     uint32 `json:"revision"`
	Text         string `json:"text"`
	Acknowledged bool   `json:"acknowledged"`
}

// One live permission question. The local reader validates the answer again.
type pageRunPrompt struct {
	Id         string `json:"id,omitempty"`
	Text       string `json:"text,omitempty"`
	Device     string `json:"device"`
	Local      bool   `json:"local"`
	Personal   bool   `json:"personal"`
	Relayed    bool   `json:"relayed"`
	DeadlineMs int64  `json:"deadline_ms,omitempty"`
}

// The sending device retains the interactive controls.
type pageRunCard struct {
	Id           string         `json:"id"`
	Device       string         `json:"device"`
	Harness      string         `json:"harness"`
	Session      string         `json:"session"`
	Project      string         `json:"project,omitempty"`
	State        string         `json:"state"`
	SentMs       int64          `json:"sent_ms"`
	Acknowledged bool           `json:"acknowledged"`
	Position     int            `json:"position,omitempty"`
	Reason       string         `json:"reason,omitempty"`
	AfterTurn    bool           `json:"after_turn,omitempty"`
	Tool         string         `json:"tool,omitempty"`
	LastWords    string         `json:"last_words,omitempty"`
	Result       string         `json:"result,omitempty"`
	Stopped      string         `json:"stopped,omitempty"`
	Prompt       *pageRunPrompt `json:"prompt,omitempty"`
	Stoppable    bool           `json:"stoppable"`
	Steer        string         `json:"steer,omitempty"`
	SwitchTo     string         `json:"switch_to,omitempty"`
	Waits        string         `json:"waits,omitempty"`
}

// Unrelated and expired prompts are indicators only. Never forward their text.
func (self *pageRunCard) answerable(now int64) bool {
	p := self.Prompt
	return self.State == "waiting" && p != nil && p.Local && p.Personal && p.Relayed && p.Id != "" &&
		strings.TrimSpace(p.Text) != "" && p.DeadlineMs > now
}

// The id of a run, a prompt or a view as the harness and this file write it, 32
// digits, however the page spelled it. Any other text stays, and names nothing.
func pageRunId(text string) string {
	id, err := sidecar.ParseId(text)
	if err != nil {
		return text
	}
	return hex.EncodeToString(id[:])
}

// Both the reader and the local operation require an exact current row.
func pageRunRows(raw json.RawMessage, offers bool, now int64) ([]json.RawMessage, map[string][sha256.Size]byte, error) {
	var rows []json.RawMessage
	if json.Unmarshal(raw, &rows) != nil || rows == nil {
		return nil, nil, errPageView
	}
	proofs := make(map[string][sha256.Size]byte, len(rows))
	for i, row := range rows {
		var id string
		var value any
		if offers {
			offer := &pageRunOffer{}
			if json.Unmarshal(row, offer) != nil {
				return nil, nil, errPageView
			}
			id, value = offer.Id, offer
		} else {
			card := &pageRunCard{}
			if json.Unmarshal(row, card) != nil {
				return nil, nil, errPageView
			}
			if card.Prompt != nil && !card.answerable(now) {
				card.Prompt = &pageRunPrompt{Device: card.Prompt.Device}
			}
			id, value = card.Id, card
		}
		if _, seen := proofs[id]; id == "" || seen {
			return nil, nil, errPageView
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			return nil, nil, errPageView
		}
		rows[i] = encoded
		proofs[id] = sha256.Sum256(encoded)
	}
	return rows, proofs, nil
}

// The desktop and page share the person operation. The page cannot specify
// an arbitrary match, origin, target, disk path, command or approval.
func pageRunMutation(args map[string]string, row json.RawMessage, now int64, offerStale time.Duration) (string, json.RawMessage, error) {
	if args["confirmed"] != "yes" {
		return "", nil, errPageView
	}
	method := ""
	var body any
	if args["op"] == "app_runs_start" {
		var offer pageRunOffer
		if json.Unmarshal(row, &offer) != nil || offer.Id == "" || offer.Id != args["offer"] || offer.Closed ||
			offer.UpdatedMs <= 0 || offer.UpdatedMs > now || now-offer.UpdatedMs >= offerStale.Milliseconds() ||
			strings.TrimSpace(offer.Binary) == "" ||
			strings.TrimSpace(args["text"]) == "" {
			return "", nil, errPageView
		}
		d := offer.Disclosure
		if d == nil || d.Id != "harness:"+offer.Binary || args["disclosure"] != d.Id || d.Version == 0 ||
			strconv.FormatUint(uint64(d.Version), 10) != args["version"] || strings.TrimSpace(d.Text) == "" {
			return "", nil, errPageView
		}
		switch args["when_busy"] {
		case "auto", "queue", "new_session":
		default:
			return "", nil, errPageView
		}
		method = "runs.start"
		body = map[string]any{"offer": offer.Id, "task": args["text"], "when_busy": args["when_busy"],
			"disclosure": map[string]any{"id": d.Id, "version": d.Version}}
	} else {
		var card pageRunCard
		if json.Unmarshal(row, &card) != nil || card.Id == "" || card.Id != pageRunId(args["run"]) {
			return "", nil, errPageView
		}
		switch card.State {
		case "waiting", "queued", "started":
		default:
			return "", nil, errPageView
		}
		switch args["op"] {
		case "app_runs_steer":
			method = "runs.steer"
			text, hasText := args["text"]
			when, hasWhen := args["when_busy"]
			if hasText && !hasWhen && strings.TrimSpace(text) != "" && (card.Steer == "immediate" || card.Steer == "after_turn") {
				body = map[string]string{"run": card.Id, "text": text}
			} else if hasWhen && !hasText && when == card.SwitchTo && (when == "queue" || when == "new_session") {
				body = map[string]string{"run": card.Id, "when_busy": when}
			} else {
				return "", nil, errPageView
			}
		case "app_runs_stop":
			if !card.Stoppable {
				return "", nil, errPageView
			}
			method = "runs.stop"
			body = map[string]string{"run": card.Id}
		case "app_runs_answer":
			decision := args["decision"]
			if !card.answerable(now) || pageRunId(args["prompt"]) != card.Prompt.Id || decision != "allow" && decision != "deny" {
				return "", nil, errPageView
			}
			method = "runs.answer"
			body = map[string]any{"run": card.Id, "prompt": card.Prompt.Id, "allow": decision == "allow"}
		default:
			return "", nil, errPageView
		}
	}
	raw, err := json.Marshal(body)
	return method, raw, err
}

// Serialize each selection without holding a lock across the local operation.
func (self *pageAttachedRuns) view(parent context.Context, member sidecar.Id, args map[string]string) (any, error) {
	if parent.Err() != nil || !self.admitted(member) {
		return nil, errPageView
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	stop := context.AfterFunc(self.ctx, cancel)
	defer stop()
	offers := args["op"] == "app_runs_offers" || args["op"] == "app_runs_start"
	reading := args["op"] == "app_runs_offers" || args["op"] == "app_runs_list"
	review, read, id := &self.cards, "runs.list", pageRunId(args["run"])
	if offers {
		review, read, id = &self.offers, "runs.offers", args["offer"]
	}
	self.stateLock.Lock()
	if review.busy || self.ctx.Err() != nil || !reading && (review.viewId == "" || pageRunId(args["view_id"]) != review.viewId) {
		self.stateLock.Unlock()
		return nil, errPageView
	}
	previous, found := review.rows[id]
	*review = pageRunReview{busy: true}
	self.stateLock.Unlock()
	defer func() {
		self.stateLock.Lock()
		review.busy = false
		self.stateLock.Unlock()
	}()
	if !reading && (!found || args["confirmed"] != "yes") {
		return nil, errPageView
	}
	raw, err := self.local(ctx, read, nil)
	if err != nil || ctx.Err() != nil || !self.admitted(member) {
		return nil, errPageView
	}
	rows, proofs, err := pageRunRows(raw, offers, self.clock.Now().UnixMilli())
	if err != nil {
		return nil, errPageView
	}
	if reading {
		var nonce [16]byte
		rand.Read(nonce[:])
		viewId := hex.EncodeToString(nonce[:])
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.ctx.Err() != nil || ctx.Err() != nil {
			return nil, errPageView
		}
		review.viewId, review.rows = viewId, proofs
		return map[string]any{"view_id": viewId, "rows": rows}, nil
	}
	if digest, ok := proofs[id]; !ok || digest != previous {
		return nil, errPageView
	}
	for _, row := range rows {
		if sha256.Sum256(row) != previous {
			continue
		}
		method, input, err := pageRunMutation(args, row, self.clock.Now().UnixMilli(), self.offerStale)
		if err != nil || ctx.Err() != nil || !self.admitted(member) {
			return nil, errPageView
		}
		result, err := self.local(ctx, method, input)
		if err != nil || ctx.Err() != nil || !self.admitted(member) {
			return nil, errPageView
		}
		if method == "runs.start" {
			var reply struct {
				Run string `json:"run"`
			}
			if json.Unmarshal(result, &reply) != nil || reply.Run == "" {
				return nil, errPageView
			}
			return reply, nil
		}
		if string(result) != "true" {
			return nil, errPageView
		}
		return true, nil
	}
	return nil, errPageView
}
