//go:build !ios_extension && !js

// A Community network's pages for a desktop app's VPN component, read by `ur daemon` (§18.6's community row;
// STORAGE-814 T62; D-SDK-35; bridge.forwarding.community): the daemon's Sidecar holds the network's store and runs the
// hand, and the app, which holds the component's channel, carries each page to the component and each standing back. It
// keeps nothing of either and reads neither, apart from refusing a standing that does not decode, as in process.
//
// The steps go over a control session of their own, since one can take as long as the paired devices take to answer, and
// the shared session carries the app's other calls meanwhile; the daemon ends the hand with that session. A daemon from
// before the method hands nothing, and the component keeps the state it has.

package sdk

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/urnetwork/sidecar"
)

// bridge.forwarding.community's params: no run begins a hand; a later step carries the component's answer to the page
// before, its standing or why it refused the page.
type sidecarControlForwardingCommunityParams struct {
	Network  string                                     `json:"network,omitempty"`
	Run      string                                     `json:"run,omitempty"`
	Standing *sidecarControlForwardingCommunityStanding `json:"standing,omitempty"`
	Refusal  string                                     `json:"refusal,omitempty"`
}

// A component's standing (sidecar.ForwarderCommunityStanding), its pin and bases encoded.
type sidecarControlForwardingCommunityStanding struct {
	Community        bool     `json:"community,omitempty"`
	Hosted           bool     `json:"hosted,omitempty"`
	Tip              []byte   `json:"tip,omitempty"`
	Heads            [][]byte `json:"heads,omitempty"`
	Wanted           []byte   `json:"wanted,omitempty"`
	NewestGeneration uint64   `json:"newest_generation,omitempty"`
	PageByteCount    int64    `json:"page_byte_count,omitempty"`
}

// One page (sidecar.ForwarderCommunityPage).
type sidecarControlForwardingCommunityPage struct {
	GenesisSha256 []byte   `json:"genesis_sha256,omitempty"`
	SignedGenesis []byte   `json:"signed_genesis,omitempty"`
	Entries       [][]byte `json:"entries,omitempty"`
	Rows          [][]byte `json:"rows,omitempty"`
	Heads         [][]byte `json:"heads,omitempty"`
	Gkm           [][]byte `json:"gkm,omitempty"`
	GkmGroup      []byte   `json:"gkm_group,omitempty"`
	Paired        [][]byte `json:"paired,omitempty"`
}

// bridge.forwarding.community's reply: the next page, or with none the hand's end and what did not go.
type sidecarControlForwardingCommunityReply struct {
	Run        string                                 `json:"run"`
	Page       *sidecarControlForwardingCommunityPage `json:"page,omitempty"`
	Incomplete []string                               `json:"incomplete,omitempty"`
	Cause      string                                 `json:"cause,omitempty"`
}

// The remote backend's Community hand-off: the daemon's, stepped over a control session.
type sidecarRemoteForwardingCommunity struct {
	backend *sidecarRemoteBackend
}

var _ sidecarForwardingCommunityCore = (*sidecarRemoteForwardingCommunity)(nil)

// See sidecarForwardingCommunityCore. settings bounds the whole hand; its other bounds are the daemon's own.
func (self *sidecarRemoteForwardingCommunity) HandForwardingCommunity(ctx context.Context, networkId sidecar.Id, settings *sidecar.ForwardingCommunityHandSettings,
	hand sidecar.ForwardingCommunityHand) (*sidecar.ForwardingCommunityHandResult, error) {
	if settings == nil {
		settings = sidecar.DefaultForwardingCommunityHandSettings()
	}
	// The hand goes by the witness's clock and nobody waits for it: unsaid, the daemon would take each step for a
	// person's request, and redial a store's holder that is away every few seconds on a device nobody uses.
	ctx = sidecar.WithoutHolderWait(ctx)
	// the daemon ends its hand at its RunTimeout; past it and a call's bound nobody answers any more
	ctx, cancel := context.WithTimeout(ctx, settings.RunTimeout+self.backend.settings.CallTimeout)
	defer cancel()
	channel, err := self.backend.dialOwn(ctx)
	if err != nil {
		return nil, sidecarSessionEndedErr(self.backend, err)
	}
	defer channel.close()
	result := &sidecar.ForwardingCommunityHandResult{}
	network := networkId.String()
	params := &sidecarControlForwardingCommunityParams{Network: network}
	for {
		reply := &sidecarControlForwardingCommunityReply{}
		if err := channel.call(ctx, sidecarControlMethodForwardingCommunity, params, false, reply); err != nil {
			var refusal *sidecarControlError
			switch {
			case errors.As(err, &refusal) && refusal.Code == sidecarControlCodeMethodNotFound:
				// a daemon from before the method: it hands nothing, however often it is asked
				return result, nil
			case refusal != nil:
				return result, err
			default:
				return result, sidecarSessionEndedErr(self.backend, err)
			}
		}
		if reply.Page == nil {
			result.Incomplete = reply.Incomplete
			if len(reply.Incomplete) == 0 && reply.Cause == "" {
				return result, nil
			}
			return result, fmt.Errorf("%w: %s", sidecar.ErrForwardingCommunityIncomplete,
				strings.TrimPrefix(reply.Cause, sidecar.ErrForwardingCommunityIncomplete.Error()+": "))
		}
		params = &sidecarControlForwardingCommunityParams{Network: network, Run: reply.Run}
		standing, err := hand(ctx, &sidecar.ForwarderCommunityPage{
			GenesisSha256: reply.Page.GenesisSha256,
			SignedGenesis: reply.Page.SignedGenesis,
			Entries:       reply.Page.Entries,
			Rows:          reply.Page.Rows,
			Heads:         reply.Page.Heads,
			Gkm:           reply.Page.Gkm,
			GkmGroup:      reply.Page.GkmGroup,
			Paired:        reply.Page.Paired,
		})
		switch {
		case errors.Is(err, errDeviceBridgeOff):
			// a device that hosts no component takes no page however often it is asked
			return result, err
		case err != nil:
			params.Refusal = err.Error()
		case standing == nil:
			params.Refusal = "the component answered no standing"
		default:
			result.Standing = standing
			params.Standing = sidecarControlForwardingCommunityStandingOf(standing)
		}
	}
}

// The standing as the control socket carries it.
func sidecarControlForwardingCommunityStandingOf(standing *sidecar.ForwarderCommunityStanding) *sidecarControlForwardingCommunityStanding {
	carried := deviceRemoteForwardingCommunityStandingOf(standing)
	return &sidecarControlForwardingCommunityStanding{
		Community:        carried.Community,
		Hosted:           carried.Hosted,
		Tip:              carried.Tip,
		Heads:            carried.Heads,
		Wanted:           carried.Wanted,
		NewestGeneration: carried.NewestGeneration,
		PageByteCount:    carried.PageByteCount,
	}
}
