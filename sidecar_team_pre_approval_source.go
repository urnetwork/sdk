//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_team_pre_approval_source.go -- whether a key can let devices in, asked of the
// Sidecar that would sign it: this app's own or the computer's.

import (
	"context"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

// The daemon's methods; TestSidecarTeamRemoteKeyMethodsMatchUr holds them and their params to its source.
const (
	sidecarControlMethodAdminAuthKeyApproveCheck  = "admin.auth_keys.pre_approve.check"
	sidecarControlMethodAdminAuthKeyApproveBegin  = "admin.auth_keys.pre_approve.begin"
	sidecarControlMethodAdminAuthKeyApproveFinish = "admin.auth_keys.pre_approve.finish"
	sidecarControlMethodAdminDelegations          = "admin.delegations.list"
)

// admin.auth_keys.pre_approve.check's params and reply, as DaemonAuthKeyApproveCheckParams and its reply name them.
type sidecarControlAuthKeyApproveCheckParams struct {
	Network string       `json:"network,omitempty"`
	TagIds  []sidecar.Id `json:"tag_ids,omitempty"`
}

type sidecarControlAuthKeyApproveCheckReply struct {
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

// sidecar's AuthKeyApprove* reasons.
const (
	sidecarControlAuthKeyApproveNoStorage   = "no_storage"
	sidecarControlAuthKeyApproveUnavailable = "unavailable"
)

// admin.auth_keys.pre_approve.begin's params, as DaemonAuthKeyApproveParams names them: public keys, and no secret.
type sidecarControlAuthKeyApproveParams struct {
	Network          string       `json:"network,omitempty"`
	SigningPublicKey []byte       `json:"signing_public_key"`
	ReaderPublicKey  []byte       `json:"reader_public_key"`
	TagIds           []sidecar.Id `json:"tag_ids"`
	MaxUses          int          `json:"max_uses"`
	NotAfterMs       int64        `json:"not_after_ms"`
}

// admin.auth_keys.pre_approve.finish's reply, as DaemonAuthKeyApproveReply names it.
type sidecarControlAuthKeyApproveReply struct {
	DelegationId    string                       `json:"delegation_id"`
	GenesisSha256   string                       `json:"genesis_sha256"`
	HeadVersion     uint64                       `json:"head_version"`
	HeadChain       string                       `json:"head_chain"`
	HolderSidecarId *sidecar.Id                  `json:"holder_sidecar_id"`
	Refusal         *sidecarControlDeviceRefusal `json:"refusal"`
}

// admin.delegations.list's reply, as urDelegationsReply names it.
type sidecarControlDelegationsReply struct {
	Items []*struct {
		DelegationId     string       `json:"delegation_id"`
		TagIds           []sidecar.Id `json:"tag_ids"`
		EndedAt          uint64       `json:"ended_at"`
		NotAfterMs       int64        `json:"not_after_ms"`
		AdmissionsLeft   uint32       `json:"admissions_left"`
		ForwardSidecarId *sidecar.Id  `json:"forward_sidecar_id"`
		GoApp            bool         `json:"go_app"`
	} `json:"items"`
}

// A Team's core that signs what lets a key's devices in.
type sidecarTeamLetsInCore interface {
	// see sidecarTeamAddSource.letsInReason
	letsInReason(ctx context.Context) string
}

// See sidecarTeamAddSource.
func (self *sidecarTeamCoreSource) letsInReason(ctx context.Context) string {
	core, err := self.accessCore()
	if err != nil {
		return sidecarTeamErrorOf(err).code
	}
	signs, ok := core.(sidecarTeamLetsInCore)
	if !ok {
		return SidecarViewNotBuilt
	}
	return signs.letsInReason(ctx)
}

// No other device joins storage that is on this device alone.
func (self *sidecarTeamLocalCore) letsInReason(ctx context.Context) string {
	if self.local.StorageMode() == sidecar.StorageModeIsland {
		return SidecarTeamKeyNoStorage
	}
	return ""
}

// See sidecarTeamCore: the computer's device signs what lets a key's devices in, and says before one is made why not.
func (self *sidecarTeamRemoteCore) preApprovalRefusal(ctx context.Context, tagIds []sidecar.Id) error {
	reply := &sidecarControlAuthKeyApproveCheckReply{}
	params := &sidecarControlAuthKeyApproveCheckParams{Network: self.followedNetwork(), TagIds: tagIds}
	if err := self.remote.call(ctx, sidecarControlMethodAdminAuthKeyApproveCheck, params, false, reply); err != nil {
		return err
	}
	switch reply.Reason {
	case "":
		return nil
	case sidecarControlAuthKeyApproveUnavailable:
		return sidecarTeamRemoteApprovalErr(sidecar.ErrPreApprovalUnavailable, reply.Message)
	}
	return sidecarTeamRemoteApprovalErr(sidecar.ErrPreApprovalRefused, reply.Message)
}

// sentinel with what the daemon's words say beside it.
func sidecarTeamRemoteApprovalErr(sentinel error, message string) error {
	if detail := strings.TrimPrefix(strings.TrimPrefix(message, sentinel.Error()), ": "); detail != "" {
		return fmt.Errorf("%w: %s", sentinel, detail)
	}
	return sentinel
}

// See sidecarTeamLetsInCore. What else keeps the device from signing is said when a key is asked for.
func (self *sidecarTeamRemoteCore) letsInReason(ctx context.Context) string {
	reply := &sidecarControlAuthKeyApproveCheckReply{}
	if err := self.remote.call(ctx, sidecarControlMethodAdminAuthKeyApproveCheck, &sidecarControlAuthKeyApproveCheckParams{Network: self.followedNetwork()}, false, reply); err != nil {
		return sidecarTeamErrorOf(sidecarTeamAccessError(err)).code
	}
	if reply.Reason == sidecarControlAuthKeyApproveNoStorage {
		return SidecarTeamKeyNoStorage
	}
	return ""
}

// See sidecarTeamCore: this app makes the key's seeds and its bundle, and the computer's device signs their public
// halves once ur daemon had the person unlock the computer, so no secret goes to the daemon or comes from it.
func (self *sidecarTeamRemoteCore) preApproveAuthKey(ctx context.Context, args *sidecar.PreApprovalArgs) (string, []byte, error) {
	approval, err := sidecar.NewPreApproval(args)
	if err != nil {
		return "", nil, err
	}
	defer approval.Erase()
	statement := approval.Statement()
	network := self.followedNetwork()
	reply := &sidecarControlAuthKeyApproveReply{}
	refusal, err := sidecarRemotePresenceAct(ctx, self.remote, network, sidecarControlMethodAdminAuthKeyApproveBegin, &sidecarControlAuthKeyApproveParams{
		Network: network, SigningPublicKey: statement.SigningPublicKey, ReaderPublicKey: statement.ReaderPublicKey, TagIds: statement.TagIds,
		MaxUses: statement.MaxUses, NotAfterMs: statement.NotAfter.UnixMilli(),
	}, sidecarControlMethodAdminAuthKeyApproveFinish, self.presenceSigner, reply)
	for _, sentinel := range []error{sidecar.ErrPreApprovalRefused, sidecar.ErrPreApprovalUnavailable} {
		if err != nil && strings.Contains(err.Error(), sentinel.Error()) {
			_, detail, _ := strings.Cut(err.Error(), sentinel.Error())
			return "", nil, sidecarTeamRemoteApprovalErr(sentinel, detail)
		}
	}
	if err != nil {
		return "", nil, sidecarTeamKeyUnlockErr(err)
	}
	if refusal == nil {
		refusal = reply.Refusal
	}
	if err := sidecarLettingInRefusalOf(refusal); err != nil {
		return "", nil, sidecarTeamKeyUnlockErr(err)
	}
	signed := &sidecar.PreApprovalSigned{HeadVersion: reply.HeadVersion}
	for _, field := range []struct {
		text  string
		bytes *[]byte
	}{{text: reply.DelegationId, bytes: &signed.DelegationId}, {text: reply.GenesisSha256, bytes: &signed.GenesisSha256}, {text: reply.HeadChain, bytes: &signed.HeadChain}} {
		decoded, err := hex.DecodeString(field.text)
		if err != nil || len(decoded) == 0 {
			return "", nil, fmt.Errorf("%w: the computer's answer names no statement", sidecar.ErrPreApprovalUnavailable)
		}
		*field.bytes = decoded
	}
	if reply.HolderSidecarId != nil {
		signed.HolderSidecarId = reply.HolderSidecarId.Bytes()
	}
	authKey, err := approval.AuthKey(signed)
	if err != nil {
		return "", nil, err
	}
	return authKey, signed.DelegationId, nil
}

// See sidecarTeamCore: what the computer's device says of the statements at the state that it verified.
func (self *sidecarTeamRemoteCore) preApprovals(ctx context.Context) []*sidecar.DelegationState {
	reply := &sidecarControlDelegationsReply{}
	if err := self.remote.call(ctx, sidecarControlMethodAdminDelegations, self.networkParams(), false, reply); err != nil {
		return nil
	}
	states := []*sidecar.DelegationState{}
	for _, item := range reply.Items {
		if item == nil || item.ForwardSidecarId != nil || item.GoApp || item.EndedAt != 0 || item.AdmissionsLeft == 0 {
			continue
		}
		delegationId, err := hex.DecodeString(item.DelegationId)
		if err != nil {
			continue
		}
		states = append(states, &sidecar.DelegationState{
			DelegationId: delegationId, TagIds: item.TagIds, NotAfter: time.UnixMilli(item.NotAfterMs), AdmissionsLeft: item.AdmissionsLeft,
		})
	}
	return states
}
