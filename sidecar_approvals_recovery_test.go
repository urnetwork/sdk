//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
	"github.com/urnetwork/sidecar/protocol/bridge"
	"google.golang.org/protobuf/proto"
)

type testRecoveryCodeConfigKeys struct {
	key *sidecar.EvsRepoKey
}

func (self *testRecoveryCodeConfigKeys) CurrentConfigKey(context.Context) (*sidecar.EvsRepoKey, error) {
	return self.key, nil
}

func (self *testRecoveryCodeConfigKeys) ConfigKeyAt(generation uint64) *sidecar.EvsRepoKey {
	if self.key.Generation() != generation {
		return nil
	}
	return self.key
}

func installTestRecoveryCodeConfig(t *testing.T, core *sidecar.Sidecar, authority *testApprovalsAuthority) (*testRecoveryCodeConfigKeys, []byte) {
	t.Helper()
	genesis := sha256.Sum256([]byte("fixture recovery code genesis"))
	if err := core.TrustFirstUse(genesis[:]); err != nil {
		t.Fatal(err)
	}
	key, _, err := sidecar.NewGkmFirstGeneration(sidecar.NewId(), sidecar.NewId(), &sidecar.GkmGenerationArgs{
		Cause:         sidecar.GkmCauseRequest,
		Auth:          authority.Pin(),
		Time:          time.Now(),
		HoldersSha256: genesis[:],
	})
	if err != nil {
		t.Fatal(err)
	}
	config := &testRecoveryCodeConfigKeys{key: key}
	t.Cleanup(core.InstallConfigKeys(config))
	return config, genesis[:]
}

type testRecoveryCodeAuthority struct {
	*testApprovalsAuthority
	binding *bridge.RecoveryBindingRow
}

func (self *testRecoveryCodeAuthority) CurrentBinding(memberId sidecar.Id) *bridge.RecoveryBindingRow {
	if memberId == self.memberId {
		return self.binding
	}
	return nil
}

// The local SDK signs exactly the binding of the returned words at the
// network's anchor. The test keeps each secret in memory and prints none of it.
func TestCreateRecoveryCodeBindsLocalAppWords(t *testing.T) {
	signer := newTestPresenceSigner(t)
	local, authority, api := newTestApprovalsSidecar(t, signer)
	core := local.Core()
	config, genesis := installTestRecoveryCodeConfig(t, core, authority)
	authority.stateLock.Lock()
	authority.liveKeys = []*bridge.KeyRow{signer.keyRow(t)}
	authority.covered[bridge.SignedType_SIGNED_RECOVERY_BIND] = true
	authority.covered[bridge.SignedType_SIGNED_RECOVERY_REBIND] = true
	authority.stateLock.Unlock()
	signer.postCount = api.postCount
	approvals := local.GetApprovals()

	checkResult := func(result *SidecarResult, posted *bridge.Signed, typ bridge.SignedType, header *bridge.StatementHeader, sealed, keyHash []byte) {
		t.Helper()
		if result == nil || !result.Ok || result.Code != "" {
			t.Fatal("the local SDK did not return a recovery code")
		}
		code, err := sidecar.ParseRecoveryCode(result.Value)
		if err != nil {
			t.Fatal("the app did not receive twelve valid recovery words")
		}
		defer code.Erase()
		if bytes.Contains(posted.GetBody(), []byte(result.Value)) || strings.Contains(result.Message, result.Value) {
			t.Fatal("the phrase appeared outside the callback's secret value")
		}
		result.Value = ""
		keys, err := code.Keys()
		if err != nil {
			t.Fatal("derive the fixture code's keys")
		}
		defer keys.Erase()
		body := &protocol.RecoveryBindBody{}
		if _, err := sidecar.OpenConfigBody(sealed, sidecar.NewConfigSealContext(typ, header), config.ConfigKeyAt, body); err != nil {
			t.Fatal("the code's signed binding did not open under the fixture config key")
		}
		networkId := core.Identity().NetworkId
		if !bytes.Equal(header.GetNetworkId(), networkId.Bytes()) ||
			!bytes.Equal(keyHash, keys.KeySha256()) ||
			!bytes.Equal(body.GetEd25519PublicKey(), keys.Ed25519PublicKey()) ||
			!bytes.Equal(body.GetXwingPublicKey(), keys.XwingPublicKey()) ||
			sidecar.VerifyRecoveryGenesisSig(body.GetEd25519PublicKey(), networkId, genesis, body.GetGenesisSig()) != nil {
			t.Fatal("the binding did not commit to the delivered code and the anchored genesis")
		}
	}

	first := awaitTestApprovalsResult(t, approvals.CreateRecoveryCode)
	posts := api.postedStatements(t)
	bind := &protocol.RecoveryBind{}
	if len(posts) != 1 || bridge.SignedType(posts[0].GetType()) != bridge.SignedType_SIGNED_RECOVERY_BIND ||
		proto.Unmarshal(posts[0].GetBody(), bind) != nil || !bytes.Equal(bind.GetMemberId(), authority.memberId.Bytes()) ||
		posts[0].GetWebauthn() == nil {
		t.Fatal("first creation did not sign one presence-covered recovery binding for this member")
	}
	checkResult(first, posts[0], bridge.SignedType_SIGNED_RECOVERY_BIND, bind.GetHeader(), bind.GetSealedBody(), bind.GetEd25519PublicKeySha256())

	// The fixture follows the first binding before the person confirms a rebind.
	t.Cleanup(core.InstallAuthority(&testRecoveryCodeAuthority{
		testApprovalsAuthority: authority,
		binding: &bridge.RecoveryBindingRow{
			KeySha256: bind.GetEd25519PublicKeySha256(),
			Signer:    authority.ownId.Bytes(),
			At:        101,
		},
	}))
	second := awaitTestApprovalsResult(t, approvals.CreateRecoveryCode)
	posts = api.postedStatements(t)
	rebind := &protocol.RecoveryRebind{}
	if len(posts) != 2 || bridge.SignedType(posts[1].GetType()) != bridge.SignedType_SIGNED_RECOVERY_REBIND ||
		proto.Unmarshal(posts[1].GetBody(), rebind) != nil || !bytes.Equal(rebind.GetMemberId(), authority.memberId.Bytes()) ||
		rebind.GetReason() != bridge.RecoveryRebindReason_RECOVERY_REBIND_REASON_ROUTINE ||
		!bytes.Equal(rebind.GetPrevSha256(), bind.GetEd25519PublicKeySha256()) ||
		bytes.Equal(rebind.GetEd25519PublicKeySha256(), bind.GetEd25519PublicKeySha256()) ||
		posts[1].GetWebauthn() == nil {
		t.Fatal("the next creation did not sign one presence-covered routine replacement of the first binding")
	}
	checkResult(second, posts[1], bridge.SignedType_SIGNED_RECOVERY_REBIND, rebind.GetHeader(), rebind.GetSealedBody(), rebind.GetEd25519PublicKeySha256())
	if !strings.Contains(second.Message, sidecar.RecoveryBackupRule) || len(signer.asked()) != 2 {
		t.Fatal("the SDK did not carry the backup rule or request presence for each act")
	}
}

func TestCreateRecoveryCodeDoesNotSignWithoutPresence(t *testing.T) {
	signer := newTestPresenceSigner(t)
	signer.mode = testPresenceRefuse
	local, authority, api := newTestApprovalsSidecar(t, signer)
	approvals := local.GetApprovals()

	unready := awaitTestApprovalsResult(t, approvals.CreateRecoveryCode)
	if unready == nil || unready.Ok || unready.Value != "" || unready.Code != SidecarCodeFailedPrecondition {
		t.Fatal("a device without an anchor unexpectedly created a recovery code")
	}
	installTestRecoveryCodeConfig(t, local.Core(), authority)
	authority.stateLock.Lock()
	authority.liveKeys = []*bridge.KeyRow{signer.keyRow(t)}
	authority.covered[bridge.SignedType_SIGNED_RECOVERY_BIND] = true
	authority.consented = false
	authority.stateLock.Unlock()

	unconsented := awaitTestApprovalsResult(t, approvals.CreateRecoveryCode)
	if unconsented == nil || unconsented.Ok || unconsented.Value != "" || unconsented.Code != SidecarCodeApprovalNotEligible ||
		len(signer.asked()) != 0 || api.postCount() != 0 {
		t.Fatal("an unconsented device was allowed to start binding a code")
	}
	authority.stateLock.Lock()
	authority.consented = true
	authority.stateLock.Unlock()

	approvals.CreateRecoveryCode(nil)
	denied := awaitTestApprovalsResult(t, approvals.CreateRecoveryCode)
	if denied == nil || denied.Ok || denied.Value != "" || denied.Code != SidecarCodeRevokeCancelled {
		t.Fatal("the refused presence was not reported safely")
	}
	if len(signer.asked()) != 1 || api.postCount() != 0 {
		t.Fatal("nil callback or refused presence attempted a binding")
	}
}

func TestCreateRecoveryCodeDoesNotUseRemoteControl(t *testing.T) {
	socket := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socket)
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method != sidecarControlMethodDevicesList {
			return nil, nil, false
		}
		return map[string]any{"devices": []string{}}, nil, true
	}
	daemon.start()
	approvals := openTestRemoteApprovals(t, socket, nil)
	if devices := approvals.GetDevices(); devices == nil || devices.Len() != 0 {
		t.Fatal("remote control did not establish a working connection")
	}
	before := len(daemon.seen())
	denied := awaitTestApprovalsResult(t, approvals.CreateRecoveryCode)
	if denied == nil || denied.Ok || denied.Value != "" || denied.Code != SidecarCodeFailedPrecondition || len(daemon.seen()) != before {
		t.Fatal("remote mode did not refuse recovery code creation without a control request")
	}
}

func TestCreateRecoveryCodeKeepsWordsForSignedPendingBindingOnly(t *testing.T) {
	code, err := sidecar.NewRecoveryCode(rand.Reader)
	if err != nil {
		t.Fatal("generate the transient fixture code")
	}
	defer code.Erase()
	words, err := code.Words()
	if err != nil {
		t.Fatal("use the transient fixture code")
	}
	expected := strings.Join(words, " ")
	rotation := &sidecar.RecoveryRotation{Words: words, Pending: true, ProposalId: make([]byte, sha256.Size)}
	pending := sidecarRecoveryCodeResultOf(rotation, sidecar.ErrSidecarActPending)
	if !pending.Ok || pending.Value != expected || !strings.Contains(pending.Message, "must approve") || strings.Contains(pending.Message, expected) {
		t.Fatal("lost post acknowledgement dropped the one copy of the signed binding's words or its pending status")
	}
	pending.Value = ""
	for _, word := range words {
		if word != "" {
			t.Fatal("the core result retained a word after handing it to the app")
		}
	}
	words, err = code.Words()
	if err != nil {
		t.Fatal("use the transient fixture code again")
	}
	failed := sidecarRecoveryCodeResultOf(&sidecar.RecoveryRotation{Words: words}, sidecar.ErrSidecarActRefused)
	if failed.Ok || failed.Value != "" || failed.Code != SidecarCodeRevokeRefused {
		t.Fatal("a refused post returned recovery words")
	}
}

func TestCreateRecoveryCodeContainsAppCallbackPanic(t *testing.T) {
	approvals := newSidecarApprovals(t.Context(), &sidecarApprovalsRemoteBackend{}, defaultSidecarApprovalsSettings(), nil)
	defer approvals.close()
	finished := make(chan struct{})
	approvals.CreateRecoveryCode(connect.NewApiCallback[*SidecarResult](func(*SidecarResult, error) {
		defer close(finished)
		panic("inert host callback exception")
	}))
	select {
	case <-finished:
	case <-time.After(testSidecarTimeout):
		t.Fatal("the application callback was not delivered")
	}
}
