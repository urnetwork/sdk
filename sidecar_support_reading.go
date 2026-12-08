//go:build !ios_extension && !js

// The person's reading of their support conversation (AN-46, AN-47): Conversation's paged form and MarkRead, over the
// local core's Sidecar (the root's support_reading.go) for the network it is enrolled in or, on the remote backend,
// over ur daemon's support.page and support.mark_read (cli/cmd_support_conversation.go) for the paired network.
//
//	Conversation({after, limit, status})  a page of the person's conversation, newest first, from one read of the
//	                                      state, marking nothing read: {v, items, cursor, outbox}, each item its stub
//	                                      and its messages and replies, each reply with unread, each message with its
//	                                      client_ref and, while this device keeps what it sent, where its agent ran,
//	                                      its files {name, type, bytes} and its bundle {events, first, last, bytes,
//	                                      kept}; cursor, empty past the last item, is what the next page's after
//	                                      takes, and the first page with no status lists the outbox's waiting
//	                                      messages. A cursor from another network or enrollment is refused
//	                                      cursor_refused, and the app starts again from the first page. A limit of 0
//	                                      or none takes the core's SupportSettings.PageItemCount. Remote: support.page
//	MarkRead(entry, seq)                  the person's read mark through seq on entry's item, the screen's own call
//	                                      once that reply was on screen; Unread, the badge, counts what is left. A seq
//	                                      past the newest marks through the newest the device holds, so a reply that
//	                                      comes later stays unread; a mark never moves back. Remote: the Confirm
//	                                      method support.mark_read, sent confirmed, the person having read it in the
//	                                      app's UI
//
// Both are the person's alone: the daemon refuses them to a caller under a harness.

package sdk

import (
	"encoding/json"
	"math"

	"github.com/urnetwork/sidecar"
)

// The control methods the person's reading calls, as ur's cmd_support_conversation.go names them;
// TestSupportReadingWireMatchesUr holds them to that source.
const (
	sidecarControlMethodSupportPage     = "support.page"
	sidecarControlMethodSupportMarkRead = "support.mark_read"
)

// A page of the person's conversation, Conversation's answer to a request with after or limit.
func (self *SidecarSupport) conversationPage(request *sidecarSupportConversationRequest) (string, error) {
	// null leaves each its zero: the first page, of the core's count
	after, limit := "", 0
	if request.After != nil {
		if err := json.Unmarshal(request.After, &after); err != nil {
			return "", err
		}
	}
	if request.Limit != nil {
		if err := json.Unmarshal(request.Limit, &limit); err != nil {
			return "", err
		}
	}
	args := self.sidecar.computeArgs()
	page := &sidecar.SupportPage{}
	var err error
	switch {
	case args.local != nil:
		networkId := args.local.NetworkId()
		if networkId == nil {
			return "", sidecar.ErrSupportUnavailable
		}
		page, err = args.local.SupportPageForNetwork(self.ctx(), *networkId, &sidecar.SupportPageArgs{
			After: after, Limit: limit, Status: request.Status,
		})
	case args.remote != nil:
		params := &sidecarControlSupportParams{
			Network: sidecarSupportNetwork(args.remote), Status: request.Status, After: after, Limit: limit,
		}
		err = args.remote.call(self.ctx(), sidecarControlMethodSupportPage, params, false, page)
	default:
		return "", errSidecarSupportNoCore
	}
	if err != nil {
		return "", err
	}
	encoded, err := json.Marshal(page)
	return string(encoded), err
}

// Marks the person's read through seq on entry's item: the screen's own call once that reply was on screen. A seq that
// names no message, 0 or less, is refused not_found, as an item the view does not hold is.
func (self *SidecarSupport) MarkRead(entry string, seq int64) error {
	_, err := traceWithReturnError(func() (bool, error) {
		if seq <= 0 {
			return false, &sidecar.SupportRefusalError{Refusal: sidecar.SupportRefusalNotFound, FileIndex: -1}
		}
		// past the newest marks through the newest, as a seq past what a uint32 holds does
		through := uint32(min(seq, math.MaxUint32))
		args := self.sidecar.computeArgs()
		switch {
		case args.local != nil:
			networkId := args.local.NetworkId()
			if networkId == nil {
				return false, sidecar.ErrSupportUnavailable
			}
			return true, args.local.SupportMarkReadForNetwork(self.ctx(), *networkId, entry, through)
		case args.remote != nil:
			params := &sidecarControlSupportParams{Network: sidecarSupportNetwork(args.remote), Entry: entry, Seq: through}
			// the person read it in the app's UI, as support.mark_read asks (D-CORE-13)
			return true, args.remote.call(self.ctx(), sidecarControlMethodSupportMarkRead, params, true, nil)
		}
		return false, errSidecarSupportNoCore
	})
	return err
}
