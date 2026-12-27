//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_indexer_notice_core.go -- where a screen reads the notice of the
// network's mail indexer (sidecar_mail_indexer_notice.go) from: this device's own
// core, or the daemon that has the network here. What the person was told is kept
// on this device alone.

import (
	"context"
	"errors"
	"time"

	"github.com/urnetwork/sidecar"
)

const (
	// How long the screen waits for that computer to answer this device: 15 s.
	sidecarIndexerAskTimeout = 15 * time.Second
	// How long the ways to set one up wait for a seller's offer: 5 s. The next read
	// of the screen asks again.
	sidecarIndexerSellerTimeout = 5 * time.Second
)

// The notice as a screen holds it. Immutable once read.
type sidecarDeskIndexerNotice struct {
	SidecarMailIndexerNotice
	// a SidecarMailSaved* value, "" while it isn't known
	savedMail string
	// the person said Got it on this device
	told bool
}

// Where a screen has it from. Each call ends when its ctx does.
type sidecarIndexerNoticeSource interface {
	// Nil where no cloud computer receives the network's mail. ask has that computer
	// answer this device first: the notice stands whatever it says.
	readIndexerNotice(ctx context.Context, ask bool) (*sidecarDeskIndexerNotice, error)
	// Keeps on this device that the person was told the notice with key.
	keepIndexerNoticeTold(ctx context.Context, key string) error
}

// The notice as the app shows it, nil for none.
func (self *sidecarDeskIndexerNotice) snapshot() *SidecarMailIndexerNotice {
	if self == nil {
		return nil
	}
	shown := self.SidecarMailIndexerNotice
	return &shown
}

func sidecarDeskIndexerNoticeOf(notice *sidecar.EnclaveIndexerNotice) *sidecarDeskIndexerNotice {
	if notice == nil {
		return nil
	}
	desk := &sidecarDeskIndexerNotice{SidecarMailIndexerNotice: SidecarMailIndexerNotice{
		Key: notice.Key(), EnclaveId: notice.EnclaveId.String(), Provider: notice.Provider,
		ProviderName: sidecarShownText(sidecarModelProviderName(notice.Provider)), Readers: sidecarMailReadersOf(notice.Provider),
		SetUpByMe: notice.Mine, SetUpBy: sidecarMailLine(notice.SignerName), SetUpByDevice: sidecarMailLine(notice.SignerDevice),
		SetUpAtMillis: notice.Designated.UnixMilli(), ReceivesFromMillis: notice.ReadAt.UnixMilli(), Receiving: notice.Receiving,
	}}
	if notice.Administrator && notice.Restarted {
		desk.Restarted, desk.StartedByDevice = true, sidecarMailLine(notice.StarterDevice)
	}
	if !notice.Answered.IsZero() {
		desk.AnsweredAtMillis = notice.Answered.UnixMilli()
	}
	switch notice.SavedMail {
	case sidecar.EnclaveSavedMailShared:
		desk.savedMail = SidecarMailSavedShared
	case sidecar.EnclaveSavedMailNotShared:
		desk.savedMail = SidecarMailSavedNotShared
	}
	return desk
}

// Who can read the mail of a computer at provider, as the app says it.
func sidecarMailReadersOf(provider string) string {
	if provider == sidecar.EnclaveProviderCathedral {
		return SidecarMailReadersCathedral
	}
	return ""
}

// Whether the app can say who can read the mail of a computer at provider: a seller that it
// knows, or a cloud of the network's own, where no seller is.
func sidecarMailReadersKnown(provider string) bool {
	return sidecarMailReadersOf(provider) != "" || sidecar.EnclaveCloudKnown(provider)
}

type sidecarIndexerNoticeParams struct {
	Network string `json:"network,omitempty"`
	Ask     bool   `json:"ask,omitempty"`
}

type sidecarIndexerNoticeReply struct {
	Notice *sidecar.EnclaveIndexerNotice `json:"notice"`
}

func (self *SidecarEnclaves) indexerNotice(ctx context.Context, ask bool) (*sidecar.EnclaveIndexerNotice, error) {
	if _, err := self.context(); errors.Is(err, ErrSidecarComputeNotBuilt) {
		// a device without a core or a daemon has nothing to tell of a network
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	if core := self.args.local; core != nil {
		if ask {
			askCtx, cancel := context.WithTimeout(ctx, sidecarIndexerAskTimeout)
			// no answer is what the notice says then
			_ = core.AskEnclaveIndexer(askCtx)
			cancel()
		}
		return core.EnclaveIndexerNotice(ctx)
	}
	reply := &sidecarIndexerNoticeReply{}
	params := &sidecarIndexerNoticeParams{Network: sidecarSupportNetwork(self.args.remote), Ask: ask}
	err := self.args.remote.call(ctx, "mail.indexer_notice", params, false, reply)
	return reply.Notice, err
}

// Whether a seller has a computer now that may receive this network's mail, for this
// person. What can't be read is no offer.
func (self *SidecarEnclaves) offersIndexer(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, sidecarIndexerSellerTimeout)
	defer cancel()
	shape, err := self.indexerShape(ctx)
	return err == nil && shape != ""
}

// See sidecarIndexerNoticeSource.
func (self *sidecarMailOwnerSource) readIndexerNotice(ctx context.Context, ask bool) (*sidecarDeskIndexerNotice, error) {
	notice, err := self.enclaves().indexerNotice(ctx, ask)
	if err != nil {
		return nil, sidecarMailReadErrorOf(err)
	}
	desk := sidecarDeskIndexerNoticeOf(notice)
	if desk != nil {
		// one that can't be read was not told: once too often is better than never
		told, err := self.indexerNoticeTold(ctx)
		desk.told = err == nil && told == desk.Key
	}
	return desk, nil
}
