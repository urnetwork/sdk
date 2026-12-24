//go:build !ios_extension && !js

package sdk

// sdk-ui-recovery's SDK half: UnlockWithRecoveryCode reaches the local core over a real state directory and the app's
// key store in memory, answers each refusal with its fixed code, writes nothing on a refusal, keeps no word in any
// answer, copies the caller's words before it returns, and sends a daemon none that it can do nothing with. The core's own
// tests open a sealed recovery copy (keys_recovery_unlock_test.go); a sidecar here cannot get one, since only an applied
// recovery binding seals it, so the opening itself is the core's to prove. Over ur daemon: sidecar_keys_lost_daemon_test.go.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// A daemon that must not be asked.
type testSidecarRecoveryRemote struct {
	sidecarBackend
	calls atomic.Int64
}

func (self *testSidecarRecoveryRemote) call(context.Context, string, any, bool, any) error {
	self.calls.Add(1)
	return errors.New("a recovery submission must not reach control mode")
}

// Calls UnlockWithRecoveryCode, clears the caller's words as soon as it returns, and waits for its one answer.
func testSidecarUnlockWithRecoveryCode(t *testing.T, app *Sidecar, input []byte) *SidecarResult {
	t.Helper()
	type answer struct {
		result      *SidecarResult
		receivedErr bool
	}
	answers := make(chan answer, 2)
	app.UnlockWithRecoveryCode(input, connect.NewApiCallback[*SidecarResult](func(result *SidecarResult, err error) {
		answers <- answer{result: result, receivedErr: err != nil}
	}))
	clear(input)
	select {
	case got := <-answers:
		if got.receivedErr || got.result == nil {
			t.Fatal("the recovery unlock did not answer with a result")
		}
		select {
		case <-answers:
			t.Fatal("the recovery unlock answered twice")
		default:
		}
		return got.result
	case <-time.After(testSidecarTimeout):
		t.Fatal("the recovery unlock did not answer")
		return nil
	}
}

// Fails if the answer is not a bare refusal with code, or if it carries any of the words.
func requireSidecarRecoveryUnlockRefusal(t *testing.T, result *SidecarResult, code string, words []byte) {
	t.Helper()
	if result.Ok || result.Value != "" || result.Message != "" || result.Code != code {
		t.Fatalf("want a bare refusal %s, got ok=%t code=%s value=%t message=%t", code, result.Ok, result.Code,
			result.Value != "", result.Message != "")
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if 0 < len(words) && bytes.Contains(encoded, bytes.Fields(words)[0]) {
		t.Fatal("the answer carries a recovery word")
	}
}

// A local app sidecar whose recorded network's key store item is lost: opened under the instance name of the person
// signed in, as an app opens each, recorded, closed, its store wiped, and opened again at keystore_lost.
func newTestSidecarRecoveryUnlockWorld(t *testing.T) (*testSidecarWorld, *Sidecar) {
	t.Helper()
	world := newTestSidecarWorld(t)
	networkId, memberId := sidecar.NewId(), sidecar.NewId()
	instance := sidecar.SidecarInstanceForMember(networkId, memberId)
	state := NewAsyncLocalState(t.TempDir())
	t.Cleanup(state.Close)
	world.space.asyncLocalState = state
	signInTestSidecarWorld(t, world, networkId, memberId.String())
	settings := DefaultSidecarSettings()
	settings.Instance = instance
	first := world.openWith(t, settings, &sidecarLocalOptions{})
	awaitTestSidecarState(t, first, sidecar.SidecarStateUnenrolled, "")
	record := sidecar.SidecarNetworkRecord{
		NetworkId:         networkId,
		ClientId:          sidecar.NewId(),
		SidecarId:         sidecar.NewId(),
		ConnectInstanceId: sidecar.NewId(),
	}
	if err := first.instance.RecordNetwork(record); err != nil {
		t.Fatal(err)
	}
	world.close(t, first)
	world.keyStore.lose()

	settings = DefaultSidecarSettings()
	settings.Instance = instance
	second := world.openWith(t, settings, &sidecarLocalOptions{})
	awaitTestSidecarState(t, second, sidecar.SidecarStateUnenrolled, sidecar.SidecarReasonKeystoreLost)
	return world, second
}

// The app of the world is signed in as memberId of a team, "" for a sign-in that names nobody.
func signInTestSidecarWorld(t *testing.T, world *testSidecarWorld, networkId sidecar.Id, memberId string) {
	t.Helper()
	byJwt := credentialTestJwt(t, gojwt.MapClaims{"network_id": networkId.String(), "user_id": sidecar.NewId().String(), "member_id": memberId})
	if err := world.space.GetAsyncLocalState().GetLocalState().SetByJwt(byJwt); err != nil {
		t.Fatal(err)
	}
}

// The core is told who is signed in as the person asks, and refuses anybody but the one whose instance this is before it
// parses a word (whose the state is inside, the core's own tests prove).
func TestUnlockWithRecoveryCodeIsForThePersonSignedIn(t *testing.T) {
	world, local := newTestSidecarRecoveryUnlockWorld(t)
	networkId, signIn := sidecarSignedInPerson(world.space)
	before := world.stateFiles(t)
	for _, c := range []struct {
		memberId string
		code     string
	}{
		{memberId: sidecar.NewId().String(), code: SidecarCodeRecoveryUnlockUnavailable},
		{memberId: "", code: SidecarCodeRecoveryUnlockUnavailable},
		{memberId: signIn.MemberId.String(), code: SidecarCodeRecoveryWords},
	} {
		signInTestSidecarWorld(t, world, networkId, c.memberId)
		result := testSidecarUnlockWithRecoveryCode(t, local, []byte("synthetic invalid recovery entry"))
		requireSidecarRecoveryUnlockRefusal(t, result, c.code, nil)
	}
	requireSameTestStateFiles(t, before, world.stateFiles(t))
}

// Through the real core: a bad word, a bad checksum, a valid code for a network whose keychain is gone, and a store
// that answers Locked are each refused with their code, and none writes the store or the state directory.
func TestUnlockWithRecoveryCodeRefusesThroughTheCoreAndWritesNothing(t *testing.T) {
	world, local := newTestSidecarRecoveryUnlockWorld(t)
	_, writeCount, deleteCount := world.keyStore.snapshot()
	before := world.stateFiles(t)

	checks := []struct {
		input []byte
		code  string
	}{
		{input: []byte("synthetic invalid recovery entry"), code: SidecarCodeRecoveryWords},
		{input: testSidecarRecoveryInput(t, true), code: SidecarCodeRecoveryChecksum},
		// recorded with no keychain, as a lost keychain.wrap leaves it: the code is good and opens nothing
		{input: testSidecarRecoveryInput(t, false), code: SidecarCodeRecoveryUnlockKeychainLost},
	}
	for _, check := range checks {
		words := bytes.Clone(check.input)
		result := testSidecarUnlockWithRecoveryCode(t, local, check.input)
		requireSidecarRecoveryUnlockRefusal(t, result, check.code, words)
		clear(words)
	}

	world.keyStore.setMode(testKeyStoreLocked)
	words := testSidecarRecoveryInput(t, false)
	kept := bytes.Clone(words)
	result := testSidecarUnlockWithRecoveryCode(t, local, words)
	requireSidecarRecoveryUnlockRefusal(t, result, SidecarCodeRecoveryUnlockStoreLocked, kept)
	clear(kept)
	world.keyStore.setMode(testKeyStoreWorking)

	if stored, nowWrites, nowDeletes := world.keyStore.snapshot(); len(stored) != 0 || nowWrites != writeCount ||
		nowDeletes != deleteCount {
		t.Errorf("a refused recovery unlock wrote the store: %d items, %d writes, %d deletes", len(stored),
			nowWrites-writeCount, nowDeletes-deleteCount)
	}
	requireSameTestStateFiles(t, before, world.stateFiles(t))
}

// A sidecar opened under a shared instance name is not one app network's, so the core refuses before it parses.
func TestUnlockWithRecoveryCodeRefusesASharedInstance(t *testing.T) {
	world := newTestSidecarWorld(t)
	first := world.open(t)
	awaitTestSidecarState(t, first, sidecar.SidecarStateUnenrolled, "")
	world.recordNetwork(t, first)
	world.close(t, first)
	world.keyStore.lose()
	second := world.open(t)
	awaitTestSidecarState(t, second, sidecar.SidecarStateUnenrolled, sidecar.SidecarReasonKeystoreLost)
	before := world.stateFiles(t)

	result := testSidecarUnlockWithRecoveryCode(t, second, []byte("synthetic invalid recovery entry"))
	requireSidecarRecoveryUnlockRefusal(t, result, SidecarCodeRecoveryUnlockUnavailable, nil)
	requireSameTestStateFiles(t, before, world.stateFiles(t))
}

// Words that are no code, and any while nobody is signed in, stay here: a daemon hears of neither.
func TestUnlockWithRecoveryCodeSendsADaemonNothingInVain(t *testing.T) {
	remote := &testSidecarRecoveryRemote{}
	app := &Sidecar{ctx: t.Context(), remote: remote}
	words := testSidecarRecoveryInput(t, false)
	kept := bytes.Clone(words)
	result := testSidecarUnlockWithRecoveryCode(t, app, words)
	requireSidecarRecoveryUnlockRefusal(t, result, SidecarCodeRecoveryNotReady, kept)
	clear(kept)
	result = testSidecarUnlockWithRecoveryCode(t, app, []byte("synthetic invalid recovery entry"))
	requireSidecarRecoveryUnlockRefusal(t, result, SidecarCodeRecoveryWords, nil)
	if remote.calls.Load() != 0 {
		t.Fatal("a remote-mode recovery unlock made a control call")
	}
}

// A closed handle, and a handle with no backend, start no core work.
func TestUnlockWithRecoveryCodeRefusesAClosedHandle(t *testing.T) {
	world := newTestSidecarWorld(t)
	local := world.open(t)
	awaitTestSidecarState(t, local, sidecar.SidecarStateUnenrolled, "")
	world.close(t, local)
	result := testSidecarUnlockWithRecoveryCode(t, local, []byte("synthetic invalid recovery entry"))
	requireSidecarRecoveryUnlockRefusal(t, result, SidecarCodeRecoveryNotReady, nil)

	empty := &Sidecar{ctx: t.Context()}
	result = testSidecarUnlockWithRecoveryCode(t, empty, []byte("synthetic invalid recovery entry"))
	requireSidecarRecoveryUnlockRefusal(t, result, SidecarCodeRecoveryNotReady, nil)
}

// A callback that throws is contained, and a nil callback starts nothing.
func TestUnlockWithRecoveryCodeContainsAHostCallbackException(t *testing.T) {
	remote := &testSidecarRecoveryRemote{}
	app := &Sidecar{ctx: t.Context(), remote: remote}
	called := make(chan struct{}, 2)
	app.UnlockWithRecoveryCode([]byte("synthetic invalid recovery entry"),
		connect.NewApiCallback[*SidecarResult](func(*SidecarResult, error) {
			called <- struct{}{}
			panic("synthetic host callback exception")
		}))
	select {
	case <-called:
	case <-time.After(testSidecarTimeout):
		t.Fatal("the recovery unlock did not answer")
	}
	app.UnlockWithRecoveryCode([]byte("synthetic invalid recovery entry"), nil)
	if remote.calls.Load() != 0 {
		t.Fatal("a recovery unlock made a control call")
	}
}

// Each core answer has its fixed code, error text never crosses, and success names the state after.
func TestSidecarRecoveryUnlockCodes(t *testing.T) {
	checks := []struct {
		err  error
		code string
	}{
		{err: sidecar.ErrRecoveryCodeWords, code: SidecarCodeRecoveryWords},
		{err: sidecar.ErrRecoveryCodeChecksum, code: SidecarCodeRecoveryChecksum},
		{err: sidecar.ErrSidecarPassLimited, code: SidecarCodeRecoveryTooMany},
		{err: sidecar.ErrRecoveryCopyKey, code: SidecarCodeRecoveryUnlockWrongCode},
		{err: sidecar.ErrRecoveryCopyAbsent, code: SidecarCodeRecoveryUnlockNoCopy},
		{err: sidecar.ErrSidecarRecoveryUnlockUnavailable, code: SidecarCodeRecoveryUnlockUnavailable},
		{err: sidecar.ErrSidecarKeystoreLost, code: SidecarCodeRecoveryUnlockKeychainLost},
		{err: sidecar.ErrSidecarRestored, code: SidecarCodeRecoveryUnlockRestored},
		{err: sidecar.ErrSidecarStoreLocked, code: SidecarCodeRecoveryUnlockStoreLocked},
		{err: sidecar.ErrSidecarStoreFailed, code: SidecarCodeRecoveryUnlockStoreFailed},
		{err: sidecar.ErrSidecarClosed, code: SidecarCodeRecoveryNotReady},
		{err: sidecar.ErrDaemonMethodPersonOnly, code: SidecarCodeRecoveryRefused},
		{err: fmt.Errorf("wrapped: %w", sidecar.ErrRecoveryCopyKey), code: SidecarCodeRecoveryUnlockWrongCode},
		{err: errors.New("synthetic unnamed core failure"), code: SidecarCodeRecoveryUnlockFailed},
	}
	for _, check := range checks {
		result := sidecarRecoveryUnlockResult(check.err, sidecar.SidecarStateUnenrolled)
		requireSidecarRecoveryUnlockRefusal(t, result, check.code, nil)
	}
	result := sidecarRecoveryUnlockResult(nil, sidecar.SidecarStateOffline)
	if !result.Ok || result.Value != string(sidecar.SidecarStateOffline) || result.Code != "" || result.Message != "" {
		t.Fatalf("an opened keychain: %+v", result)
	}
}
