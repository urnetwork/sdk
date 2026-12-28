//go:build !ios_extension && !sidecar_http && !js && !ios && !android && !sdk_mobile_bind

package sdk

import (
	"bytes"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The daemon's methods and the names of their params, as an app that follows ur sends them.
func TestSidecarTeamRemoteKeyMethodsMatchUr(t *testing.T) {
	for own, name := range map[string]string{
		sidecarControlMethodAdminAuthKeyApproveCheck:  sidecar.DaemonMethodAuthKeyApproveCheck,
		sidecarControlMethodAdminAuthKeyApproveBegin:  sidecar.DaemonMethodAuthKeyApproveBegin,
		sidecarControlMethodAdminAuthKeyApproveFinish: sidecar.DaemonMethodAuthKeyApproveFinish,
		sidecarControlMethodAdminAuthKeyNames:         sidecar.DaemonMethodAuthKeyNames,
		sidecarControlMethodAdminAuthKeyName:          sidecar.DaemonMethodAuthKeyName,
		sidecarControlAuthKeyApproveNoStorage:         sidecar.AuthKeyApproveNoStorage,
		sidecarControlAuthKeyApproveUnavailable:       sidecar.AuthKeyApproveUnavailable,
	} {
		if own != name {
			t.Errorf("the daemon has %q for %q", name, own)
		}
	}
	id := sidecar.Id{4}
	for _, sent := range []struct {
		own  any
		core any
	}{
		{own: &sidecarControlAuthKeyApproveCheckParams{Network: "n", TagIds: []sidecar.Id{id}}, core: &sidecar.DaemonAuthKeyApproveCheckParams{Network: "n", TagIds: []sidecar.Id{id}}},
		{own: &sidecarControlAuthKeyApproveParams{Network: "n", SigningPublicKey: []byte{1}, ReaderPublicKey: []byte{2}, TagIds: []sidecar.Id{id}, MaxUses: 3, NotAfterMs: 4},
			core: &sidecar.DaemonAuthKeyApproveParams{Network: "n", SigningPublicKey: []byte{1}, ReaderPublicKey: []byte{2}, TagIds: []sidecar.Id{id}, MaxUses: 3, NotAfterMs: 4}},
	} {
		ownJson, _ := json.Marshal(sent.own)
		coreJson, _ := json.Marshal(sent.core)
		if !bytes.Equal(ownJson, coreJson) {
			t.Errorf("the app sends %s, and the daemon reads %s", ownJson, coreJson)
		}
	}
}

// An app that follows the computer's daemon makes the key's seeds itself: the daemon signs their public halves by the
// person's presence, and the key's bundle holds what it answered. What still lets devices in comes from the daemon's own
// list, without what ended, has no use left or only forwards.
func TestSidecarTeamRemoteCoreMakesAKeyThatLetsDevicesIn(t *testing.T) {
	signer := newTestPresenceSigner(t)
	actId, tagId, holderId := sidecar.Id{9}, sidecar.Id{4}, sidecar.Id{5}
	countersigned := []byte("the act's countersigned bytes, as the daemon built them")
	landed := &sidecar.DaemonAuthKeyApproveReply{
		DelegationId: hex.EncodeToString(teamTestDelegationId(1)), GenesisSha256: hex.EncodeToString(teamTestDelegationId(2)), HeadVersion: 12,
		HeadChain: hex.EncodeToString(teamTestDelegationId(3)), HolderSidecarId: &holderId,
	}
	expire := time.Now().Add(time.Hour).Truncate(time.Millisecond)
	item := func(value byte, left int, ended int, forward *sidecar.Id) map[string]any {
		return map[string]any{"delegation_id": hex.EncodeToString(teamTestDelegationId(value)), "tag_ids": []sidecar.Id{tagId}, "at": 7, "not_after_ms": expire.UnixMilli(),
			"admissions_left": left, "ended_at": ended, "agent_ids": []sidecar.Id{}, "forward_sidecar_id": forward}
	}
	goApp := item(5, 2, 0, nil)
	goApp["go_app"] = true
	daemon := &testAuthFeaturesDaemon{replies: map[string]any{
		sidecarControlMethodAdminAuthKeyApproveCheck:  &sidecar.DaemonAuthKeyApproveCheckReply{},
		sidecarControlMethodAdminAuthKeyApproveBegin:  map[string]any{"act_id": actId, "countersigned": countersigned},
		sidecarControlMethodAdminAuthKeyApproveFinish: landed,
		sidecarControlMethodAdminDelegations:          map[string]any{"items": []any{item(1, 2, 0, nil), item(2, 0, 0, nil), item(3, 2, 8, nil), item(4, 2, 0, &holderId), goApp}},
	}}
	core := &sidecarTeamRemoteCore{remote: daemon, presenceSigner: signer}
	if err := core.preApprovalRefusal(t.Context(), []sidecar.Id{tagId}); err != nil || core.letsInReason(t.Context()) != "" {
		t.Fatalf("refused: %v", err)
	}
	before := len(daemon.taken())

	// as server writes a key: lowercase base32 without padding
	keyEncoding := base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)
	bearer := "ur-authkey-" + keyEncoding.EncodeToString(bytes.Repeat([]byte{1}, 16)) + "-" + keyEncoding.EncodeToString(bytes.Repeat([]byte{2}, 32))
	args := &sidecar.PreApprovalArgs{AuthKey: bearer, TagIds: []sidecar.Id{tagId}, MaxUses: 2, NotAfter: expire}
	if _, err := sidecar.ParseAuthKey(bearer, nil); err != nil {
		t.Fatalf("the test's key does not parse: %v", err)
	}
	text, delegationId, err := core.preApproveAuthKey(t.Context(), args)
	if err != nil || !bytes.Equal(delegationId, teamTestDelegationId(1)) {
		t.Fatalf("made for %x, %v", delegationId, err)
	}
	authKey, err := sidecar.ParseAuthKey(text, nil)
	if err != nil {
		t.Fatal(err)
	}
	bundle := authKey.Bundle()
	if !bytes.Equal(bundle.DelegationId, delegationId) || bundle.HeadVersion != 12 || !bytes.Equal(bundle.HolderSidecarId, holderId.Bytes()) ||
		!slices.EqualFunc(bundle.TagIds, [][]byte{tagId.Bytes()}, bytes.Equal) {
		t.Errorf("the key's bundle is of %x at %d", bundle.DelegationId, bundle.HeadVersion)
	}
	calls := daemon.taken()[before:]
	connect.AssertEqual(t, len(calls), 2)
	begun, finished := &sidecar.DaemonAuthKeyApproveParams{}, &sidecar.DaemonPresenceFinishParams{}
	testTeamRoleDecode(t, calls[0], sidecar.DaemonMethodAuthKeyApproveBegin, true, begun)
	testTeamRoleDecode(t, calls[1], sidecar.DaemonMethodAuthKeyApproveFinish, true, finished)
	if begun.MaxUses != 2 || begun.NotAfterMs != expire.UnixMilli() || !slices.Equal(begun.TagIds, args.TagIds) || finished.ActId != actId || !signer.verifies(finished.Evidence, countersigned) {
		t.Errorf("begun with %+v, finished with %+v", begun, finished)
	}
	for _, secret := range [][]byte{bundle.DelegationSigningSeed, bundle.DelegationReaderSeed} {
		encoded, _ := json.Marshal(secret)
		for _, call := range calls {
			if bytes.Contains(call.params, bytes.Trim(encoded, `"=`)) || bytes.Contains(call.params, []byte(bearer)) {
				t.Errorf("%s was sent a secret of the key", call.method)
			}
		}
	}

	standing := core.preApprovals(t.Context())
	if len(standing) != 1 || !bytes.Equal(standing[0].DelegationId, teamTestDelegationId(1)) || standing[0].AdmissionsLeft != 2 || !standing[0].NotAfter.Equal(expire) {
		t.Errorf("still letting in: %+v", standing)
	}
	for _, c := range []struct {
		reply  *sidecar.DaemonAuthKeyApproveCheckReply
		want   error
		reason string
	}{
		{reply: &sidecar.DaemonAuthKeyApproveCheckReply{Reason: sidecar.AuthKeyApproveNoStorage, Message: sidecar.ErrPreApprovalStorage.Error()}, want: sidecar.ErrPreApprovalRefused, reason: SidecarTeamKeyNoStorage},
		{reply: &sidecar.DaemonAuthKeyApproveCheckReply{Reason: sidecar.AuthKeyApproveRole, Message: "no"}, want: sidecar.ErrPreApprovalRefused},
		{reply: &sidecar.DaemonAuthKeyApproveCheckReply{Reason: sidecar.AuthKeyApproveUnavailable}, want: sidecar.ErrPreApprovalUnavailable},
	} {
		daemon.replies[sidecarControlMethodAdminAuthKeyApproveCheck] = c.reply
		if err := core.preApprovalRefusal(t.Context(), args.TagIds); !errors.Is(err, c.want) || core.letsInReason(t.Context()) != c.reason {
			t.Errorf("%s says %v", c.reply.Reason, err)
		}
	}
	// the person closed the computer's prompt, which the first call waits for
	begins := daemon.replies[sidecarControlMethodAdminAuthKeyApproveBegin]
	daemon.replies[sidecarControlMethodAdminAuthKeyApproveBegin] = map[string]any{"refusal": &sidecar.DaemonDeviceRefusal{Code: sidecar.DaemonRecoveryUnlockPrefix + string(sidecar.PersonUnlockDeclined)}}
	var refused *sidecarTeamError
	if text, _, err := core.preApproveAuthKey(t.Context(), args); text != "" || !errors.As(err, &refused) || refused.code != sidecarTeamViewNotUnlocked {
		t.Errorf("a prompt that was closed: %v", err)
	}
	daemon.replies[sidecarControlMethodAdminAuthKeyApproveBegin] = begins
	landed.HeadChain = ""
	if text, _, err := core.preApproveAuthKey(t.Context(), args); text != "" || !errors.Is(err, sidecar.ErrPreApprovalUnavailable) {
		t.Errorf("an answer without a head made a key: %v", err)
	}
}
