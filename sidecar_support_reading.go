//go:build !ios_extension && !js

// Conversation's paged form and MarkRead (AN-46, AN-47) read or mark the same person's enrolled support view.
// A Support handle keeps the original reading scope after its first page. Once that scope ends, the screen opens
// another Support handle. MarkRead is the screen's confirmed act after showing a reply from that handle.
//
//	Paged Conversation({"after","limit","status"}) answers {"v","items","cursor","outbox"} from one snapshot.
//	Each reply carries unread. The cursor is empty on the last page. A message carries its client_ref and available
//	sent metadata. The first unfiltered page also includes the person's pending outbox. No reply is marked by paging.
//
// The remote backend requests a reading scope for its explicitly selected enrollment. Each subsequent control
// request names that scope so the daemon can verify the original owner before opening or replacing the state.

package sdk

import (
	"context"
	"encoding/json"
	"math"

	"github.com/urnetwork/sidecar"
)

// The control methods the person's reading calls, as ur's cmd_support_conversation.go names them.
const (
	sidecarControlMethodSupportReading  = "support.reading_scope"
	sidecarControlMethodSupportPage     = "support.page"
	sidecarControlMethodSupportMarkRead = "support.mark_read"
)

type sidecarControlSupportReadingReply struct {
	ReadingScope string `json:"reading_scope"`
}

// The selected enrollment as seen by the opening SDK backend.
type sidecarSupportReadingSelection struct {
	network    string
	sidecarId  string
	generation int64
	revision   uint64
}

// The original Core or remote backend and its opaque proof of the selected person's store opening.
type sidecarSupportReading struct {
	local     *sidecar.Sidecar
	remote    sidecarBackend
	selection sidecarSupportReadingSelection
	networkId sidecar.Id
	binding   string
	account   *sidecarSupportAccount
}

// Samples the paired selection, requiring its status to have named the installed generation.
func (self *sidecarRemoteBackend) supportReadingSelection() sidecarSupportReadingSelection {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed || self.networkId == nil || self.status.sidecarId == nil ||
		self.status.generation <= 0 || self.status.generation != self.generationFloor ||
		(self.status.state != sidecarRemoteStateOnline && self.status.state != sidecarRemoteStateOffline) {
		return sidecarSupportReadingSelection{}
	}
	return sidecarSupportReadingSelection{
		network: self.networkId.String(), sidecarId: self.status.sidecarId.String(),
		generation: self.status.generation, revision: self.identityRevision,
	}
}

// Captures the SDK backend once. A remote backend without a bound selection never falls through to daemon defaults.
func sidecarSupportReadingSelectionOf(args *sidecarComputeArgs) sidecarSupportReadingSelection {
	if args.local != nil {
		if identity := args.local.Identity(); identity != nil {
			return sidecarSupportReadingSelection{
				network: identity.NetworkId.String(), sidecarId: identity.SidecarId.String(), generation: identity.Generation,
			}
		}
	}
	if selected, ok := args.remote.(interface {
		supportReadingSelection() sidecarSupportReadingSelection
	}); ok {
		return selected.supportReadingSelection()
	}
	return sidecarSupportReadingSelection{}
}

// Captures the SDK owner before its underlying Core or channel begins shutdown.
func (self *SidecarSupport) readingBackend() *sidecarComputeArgs {
	owner := self.sidecar
	owner.stateLock.Lock()
	defer owner.stateLock.Unlock()
	if owner.closed {
		return &sidecarComputeArgs{}
	}
	return &sidecarComputeArgs{local: owner.local, remote: owner.remote}
}

// Returns a stable reference to the screen's original reading. A mark always requires a page the screen owns. ctx ends
// the calls it makes alone: whether the reading is still the screen's is asked under the owner's.
func (self *SidecarSupport) startReading(ctx context.Context, allowOpen bool) (*sidecarSupportReading, error) {
	self.readingLock.Lock()
	reading, retired := self.reading, self.readingRetired
	self.readingLock.Unlock()
	if retired {
		return nil, sidecar.ErrSupportUnavailable
	}
	if reading != nil {
		if !self.readingCurrent(self.ctx(), reading) {
			self.retireReading(reading)
			return nil, sidecar.ErrSupportUnavailable
		}
		return reading, nil
	}
	if !allowOpen || ctx.Err() != nil {
		return nil, sidecar.ErrSupportUnavailable
	}
	args := self.readingBackend()
	selection := sidecarSupportReadingSelectionOf(args)
	if selection.network == "" || selection.sidecarId == "" || selection.generation <= 0 {
		return nil, sidecar.ErrSupportUnavailable
	}
	account, err := self.captureReadingAccount()
	if err != nil {
		return nil, err
	}
	var memberId sidecar.Id
	if account != nil {
		if account.stamp.network != selection.network {
			return nil, sidecar.ErrSupportUnavailable
		}
		memberId = account.stamp.member
	}
	reading = &sidecarSupportReading{local: args.local, remote: args.remote, selection: selection, account: account}
	switch {
	case reading.local != nil:
		networkId, err := sidecar.ParseId(selection.network)
		if err != nil {
			return nil, sidecar.ErrSupportUnavailable
		}
		sidecarId, err := sidecar.ParseId(selection.sidecarId)
		if err != nil {
			return nil, sidecar.ErrSupportUnavailable
		}
		reading.networkId = networkId
		reading.binding, err = reading.local.SupportReadingScopeForNetwork(ctx, networkId, sidecarId, selection.generation, memberId)
		if err != nil {
			return nil, err
		}
	case reading.remote != nil:
		params := &sidecarControlSupportParams{
			Network: selection.network, SidecarId: selection.sidecarId, Generation: selection.generation, MemberId: memberId,
		}
		reply := &sidecarControlSupportReadingReply{}
		if err := reading.remote.call(ctx, sidecarControlMethodSupportReading, params, false, reply); err != nil {
			return nil, err
		}
		reading.binding = reply.ReadingScope
	}
	if reading.binding == "" || !self.readingCurrent(ctx, reading) {
		return nil, sidecar.ErrSupportUnavailable
	}
	return reading, nil
}

// Once this handle observes a different owner it cannot resume if the SDK later selects the original one again.
func (self *SidecarSupport) retireReading(reading *sidecarSupportReading) {
	self.readingLock.Lock()
	defer self.readingLock.Unlock()
	if self.reading == reading {
		self.readingRetired = true
	}
}

// Checks the SDK's starting selection and backend at the call and publication boundaries.
func (self *SidecarSupport) readingCurrent(ctx context.Context, reading *sidecarSupportReading) bool {
	return reading.account.withCurrent(func() error { return self.checkReadingBackend(ctx, reading) }) == nil
}

// Checks the backend while the app account remains held, where one exists.
func (self *SidecarSupport) checkReadingBackend(ctx context.Context, reading *sidecarSupportReading) error {
	args := self.readingBackend()
	if ctx.Err() != nil || args.local != reading.local || args.remote != reading.remote ||
		sidecarSupportReadingSelectionOf(args) != reading.selection {
		return sidecar.ErrSupportUnavailable
	}
	if reading.account == nil {
		account, err := self.captureReadingAccount()
		if err != nil || account != nil {
			return sidecar.ErrSupportUnavailable
		}
	}
	return nil
}

// Keeps a local mark's atomic rename on the original SDK owner, including the interval before Core teardown.
func (self *SidecarSupport) commitReadingWithOwner(ctx context.Context, reading *sidecarSupportReading, commit func() error) error {
	self.readingLock.Lock()
	defer self.readingLock.Unlock()
	if self.readingRetired || self.reading != reading {
		return sidecar.ErrSupportUnavailable
	}
	owner := self.sidecar
	if !owner.stateLock.TryLock() {
		return sidecar.ErrSupportUnavailable
	}
	defer owner.stateLock.Unlock()
	if owner.closed || owner.local != reading.local || ctx.Err() != nil {
		return sidecar.ErrSupportUnavailable
	}
	if reading.account == nil && owner.forwarding != nil {
		if !owner.forwarding.stateLock.TryLock() {
			return sidecar.ErrSupportUnavailable
		}
		defer owner.forwarding.stateLock.Unlock()
		if owner.forwarding.device != nil {
			return sidecar.ErrSupportUnavailable
		}
	}
	return commit()
}

// A page of the person's conversation, Conversation's answer to a request with after or limit.
func (self *SidecarSupport) conversationPage(request *sidecarSupportConversationRequest) (string, error) {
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
	page, err := self.readPage(self.ctx(), after, limit, request.Status)
	if err != nil {
		return "", err
	}
	encoded, err := json.Marshal(page)
	return string(encoded), err
}

// Reads a page of the person's conversation and marks nothing read: the items after the cursor after, empty for the
// newest, at most limit of them, of status where one is named.
func (self *SidecarSupport) readPage(ctx context.Context, after string, limit int, status string) (*sidecar.SupportPage, error) {
	reading, err := self.startReading(ctx, true)
	if err != nil {
		return nil, err
	}
	page := &sidecar.SupportPage{}
	if err := reading.account.withDevice(func() error {
		var err error
		if reading.local != nil {
			page, err = reading.local.SupportPageForNetwork(ctx, reading.networkId, &sidecar.SupportPageArgs{
				After: after, Limit: limit, Status: status, ReadingScope: reading.binding,
			})
		} else {
			params := &sidecarControlSupportParams{
				Network: reading.selection.network, Status: status, After: after, Limit: limit, ReadingScope: reading.binding,
			}
			err = reading.remote.call(ctx, sidecarControlMethodSupportPage, params, false, page)
		}
		if err != nil {
			return err
		}
		if page == nil || page.V != 1 || page.Items == nil {
			return sidecar.ErrSupportUnavailable
		}
		return reading.account.withCurrentAtDevice(func() error {
			if err := self.checkReadingBackend(self.ctx(), reading); err != nil {
				return err
			}
			self.readingLock.Lock()
			defer self.readingLock.Unlock()
			if self.readingRetired || (self.reading != nil && self.reading.binding != reading.binding) {
				return sidecar.ErrSupportUnavailable
			}
			if self.reading == nil {
				self.reading = reading
			}
			return nil
		})
	}); err != nil {
		// a read that ctx ended says nothing of the reading
		if !self.readingCurrent(self.ctx(), reading) {
			self.retireReading(reading)
		}
		return nil, err
	}
	return page, nil
}

// Marks the person's read through seq on the item shown by this Support handle. A seq past the newest marks through
// the newest that the device holds. Zero or negative is refused as not_found.
func (self *SidecarSupport) MarkRead(entry string, seq int64) error {
	_, err := traceWithReturnError(func() (bool, error) {
		if seq <= 0 {
			return false, &sidecar.SupportRefusalError{Refusal: sidecar.SupportRefusalNotFound, FileIndex: -1}
		}
		through := uint32(min(seq, math.MaxUint32))
		ctx := self.ctx()
		reading, err := self.startReading(ctx, false)
		if err != nil {
			return false, err
		}
		if reading.local != nil {
			err = reading.account.withDevice(func() error {
				return reading.local.SupportMarkReadInScopeForNetwork(ctx, reading.networkId, reading.binding, entry, through, func(commit func() error) error {
					return reading.account.withCurrentAtDevice(func() error {
						return self.commitReadingWithOwner(ctx, reading, commit)
					})
				})
			})
		} else {
			params := &sidecarControlSupportParams{
				Network: reading.selection.network, Entry: entry, Seq: through, ReadingScope: reading.binding,
			}
			err = reading.account.withCurrent(func() error {
				if err := self.checkReadingBackend(ctx, reading); err != nil {
					return err
				}
				return reading.remote.call(ctx, sidecarControlMethodSupportMarkRead, params, true, nil)
			})
		}
		if !self.readingCurrent(ctx, reading) {
			self.retireReading(reading)
			return false, sidecar.ErrSupportUnavailable
		}
		return err == nil, err
	})
	return err
}
