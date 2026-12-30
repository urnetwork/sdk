//go:build !sidecar_page

package sdk

// A sign-up whose answer was lost resumes with its idempotency key (owner
// decision 2026-12-14, SDK-6).
//
// A sign-up (Api.NetworkCreate) is one operation that can span calls: its key
// is kept from its first request until a definitive answer, a network or a
// refusal, and a call for the same sign-up while it waits sends the first
// request again with that key. A seedphrase sign-up answered with its network
// goes on waiting until the app hands over the network's token (Api.SetByJwt),
// which shows that it has the answer: until then, a call for the same sign-up
// gets the same network and phrase. A token of the network the sign-up was sent
// from shows nothing: an app that starts again hands over its own older token
// first, and a refresh hands over a new one. The server records network create in
// Postgres for 5 minutes, with the request's fingerprint in the record's key
// (server routeidempotency/routes.go), so the request sent again is answered
// with what its first copy did: the network, its token, and for a seedphrase
// sign-up the recovery phrase, which exists nowhere else. With a new key, a
// second seedphrase sign-up made a second network, and the first, with its
// phrase, was lost; any other sign-up was refused, because the name or the
// account was taken by the person's own new network.
//
// The same sign-up is the same request: its body, byte for byte, but for a
// seedphrase sign-up's network name, which the server draws itself, so an app
// may send a new placeholder each time (Android does). A seedphrase sign-up
// that resumes sends the first request's name again. A different request is a
// new sign-up with a new key, and it takes the place of the one waiting. A
// sign-up waits at most SignUpResumeSettings.ResumeTimeoutMillis from its first
// request, which ends before the server's record does: after it, a call is a
// new sign-up again, as CODESTYLE's operation deadline has it.
//
// Where a waiting sign-up lives:
//   - A seedphrase sign-up survives a restart, in the LocalState the api
//     keeps it in (the network space's, setSignUpStore): its answer is the
//     only copy of the recovery phrase, so an app that restarts while the
//     answer is lost must still get it. Its request holds no secret beyond a
//     balance code, and the file keeps only the key, the request's sha-256,
//     the placeholder name, the time of the first request, the id of the
//     network it was sent from, and the switches the person set (the product
//     updates tick, the referral code, whether a balance code went with it,
//     never the code), which PendingSignUp answers so an app can hold its
//     form to them. The answer, its phrase and its token are never kept. A
//     sign-out removes it with the account's state (LocalState.Logout).
//   - A sign-up with an email or phone, a sign-in provider's token or a
//     wallet waits in memory only, one at a time: its body holds a password,
//     a provider's token or a wallet's signature, which the sdk never writes
//     to storage. After a restart its account, if it was made, is found by
//     signing in with the same sign-in, and a provider's new token makes a
//     different request anyway.
//
// Two calls of one waiting sign-up at once share its key: the server answers
// the second that the first is in progress, then with the first's answer.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

// Where a LocalState keeps the seedphrase sign-up that waits to resume.
const pendingSignUpFileName = ".pending_sign_up"

// A sign-up that waits to resume, as the api keeps it and every app reads it
// (SDK-A3): an app's discovery sign-in, which finds an account a sign-up made
// once the sign-up no longer resumes, runs past the same window.
type SignUpResumeSettings struct {
	// How long after its first request a sign-up keeps its key for a call of
	// the same sign-up, in milliseconds. Four minutes: it ends before the
	// server's record of a network create, which is kept 5 minutes from its
	// first copy's claim (server router/idempotency.go
	// DefaultDurableCredentialIdempotencySettings), so a request sent again
	// always meets the record and is answered with what the first copy did,
	// never run again under the key. Non-positive keeps no sign-up waiting.
	ResumeTimeoutMillis int64 `json:"resume_timeout_millis"`
}

// A new instance on every call. Exported to gomobile and the c abi.
func DefaultSignUpResumeSettings() *SignUpResumeSettings {
	return &SignUpResumeSettings{
		ResumeTimeoutMillis: (4 * time.Minute).Milliseconds(),
	}
}

// A sign-up that waits to resume: what a LocalState keeps of a seedphrase
// sign-up, and what memory keeps of another. None of it is a secret.
type signUpRecord struct {
	// the key of the sign-up's requests
	Key string `json:"key"`
	// the sha-256, hex, of the request a call must make to resume the
	// sign-up (networkCreateFingerprint)
	Fingerprint string `json:"fingerprint"`
	// the network name the first request sent, which a seedphrase sign-up
	// sends again
	NetworkName string `json:"network_name,omitempty"`
	// the first request's time, unix milliseconds
	StartTimeMillis int64 `json:"start_time_millis"`
	// the network whose token the first request carried, "" for none: another
	// token of it does not end the sign-up (signedIn)
	SentNetworkId string `json:"sent_network_id,omitempty"`
	// what the person set in the request, for PendingSignUp: the product
	// updates tick, the referral code, whether a balance code went with it
	// (never the code), and the email or phone it signs up with
	ProductUpdatesOptOut bool   `json:"product_updates_opt_out,omitempty"`
	ReferralCode         string `json:"referral_code,omitempty"`
	HasBalanceCode       bool   `json:"has_balance_code,omitempty"`
	UserAuth             string `json:"user_auth,omitempty"`
}

// A sign-up that waits to resume (Api.PendingSignUp), since its outcome is
// still unknown or, for a seedphrase sign-up, the app has not handed over its
// network's token yet, with what the person set in its request: a call of the
// same request resumes it, so an app that knows these can offer "Finish
// signing up" and lock its form to them, after a restart too. A call with any
// of them changed is a new sign-up.
type PendingSignUp struct {
	// a seedphrase sign-up; else one with an email or phone, a sign-in
	// provider or a wallet
	Seedphrase bool `json:"seedphrase"`
	// how much longer it waits, in milliseconds; past it a call is a new
	// sign-up (SignUpResumeSettings)
	RemainingMillis int64 `json:"remaining_millis"`
	// when its first request was made, unix milliseconds
	StartTimeMillis int64 `json:"start_time_millis"`
	// the "Periodic product updates" line unticked (NetworkCreateArgs)
	ProductUpdatesOptOut bool `json:"product_updates_opt_out"`
	// the referral code it carried, "" for none
	ReferralCode string `json:"referral_code,omitempty"`
	// a balance code went with it: the call must carry the same code, which
	// the sdk does not keep, since it is a secret
	HasBalanceCode bool `json:"has_balance_code"`
	// the email or phone it signs up with, "" for a seedphrase, sign-in
	// provider or wallet sign-up
	UserAuth string `json:"user_auth,omitempty"`
	// the network name the person chose, "" for a seedphrase sign-up, whose
	// network the server names
	NetworkName string `json:"network_name,omitempty"`
}

// The sign-ups an api keeps to resume: a seedphrase one and one other.
// Safe for concurrent use. stateLock also serializes the reads and writes of
// the seedphrase sign-up's file, so the file and a call agree.
type apiSignUps struct {
	settings *SignUpResumeSettings
	// the clock of a sign-up's lifetime; the real one outside tests
	now func() time.Time

	stateLock sync.Mutex
	// the LocalState that keeps the seedphrase sign-up across a restart; nil
	// keeps it in memory (seedphrase)
	store *LocalState
	// the seedphrase sign-up waiting without a store, nil for none
	seedphrase *signUpRecord
	// the other sign-up waiting, nil for none
	other *signUpRecord
}

func newApiSignUps(settings *SignUpResumeSettings) *apiSignUps {
	return &apiSignUps{
		settings: settings,
		now:      time.Now,
	}
}

// One call's part in a sign-up: the key its requests carry, and whether the
// call waits in a slot that a definitive answer ends.
type apiSignUp struct {
	key        string
	seedphrase bool
	waits      bool
}

// Sends each request through httpPostRaw with the sign-up's key, in place of
// the key of the call's operation, whose deadline and retries still apply.
func (self *apiSignUp) httpPostRaw(httpPostRaw connect.HttpPostRawFunction) connect.HttpPostRawFunction {
	return func(ctx context.Context, requestUrl string, requestBodyBytes []byte, byJwt string) ([]byte, error) {
		return httpPostRaw(connect.WithIdempotencyKey(ctx, self.key), requestUrl, requestBodyBytes, byJwt)
	}
}

// Keeps a seedphrase sign-up waiting to resume in store (the network space's
// LocalState), across a restart. Nil keeps it in memory.
func (self *apiSignUps) setStore(store *LocalState) {
	if self == nil {
		return
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.store = store
	self.seedphrase = nil
}

// The local state set last, nil for none.
func (self *apiSignUps) getStore() *LocalState {
	if self == nil {
		return nil
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.store
}

// Starts a call of the sign-up args asks for, whose operation's own key is
// newKey and whose requests carry byJwt: it resumes the sign-up that waits for
// the same request, with that sign-up's key and, for a seedphrase sign-up, the
// first request's network name, or it starts a new one with newKey, which
// takes the slot. Returns the call's part, the args to send, and a failure to
// save the seedphrase sign-up, which then waits in memory only.
func (self *apiSignUps) begin(args *NetworkCreateArgs, newKey string, byJwt string) (*apiSignUp, *NetworkCreateArgs, error) {
	if self == nil || args == nil || self.resumeTimeout() <= 0 {
		return &apiSignUp{key: newKey}, args, nil
	}
	seedphrase := networkCreateIsSeedphrase(args)
	fingerprint, err := networkCreateFingerprint(args, seedphrase)
	if err != nil {
		// the call's own marshal fails the same way
		return &apiSignUp{key: newKey}, args, nil
	}
	now := self.now()

	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if waiting := self.waitingWithLock(seedphrase); waiting != nil && waiting.Fingerprint == fingerprint && self.liveAt(waiting, now) {
		if seedphrase {
			resumed := *args
			resumed.NetworkName = waiting.NetworkName
			args = &resumed
		}
		return &apiSignUp{key: waiting.Key, seedphrase: seedphrase, waits: true}, args, nil
	}
	storeErr := self.setWaitingWithLock(seedphrase, &signUpRecord{
		Key:                  newKey,
		Fingerprint:          fingerprint,
		NetworkName:          args.NetworkName,
		StartTimeMillis:      now.UnixMilli(),
		SentNetworkId:        byJwtNetworkId(byJwt),
		ProductUpdatesOptOut: args.ProductUpdatesOptOut,
		ReferralCode:         args.ReferralCode,
		HasBalanceCode:       args.BalanceCode != "",
		UserAuth:             args.UserAuth,
	})
	return &apiSignUp{key: newKey, seedphrase: seedphrase, waits: true}, args, storeErr
}

// Ends the call's part with result or err, the call's end: a definitive answer
// ends the sign-up, unless another sign-up took its slot meanwhile; anything
// else keeps it waiting, and so does a seedphrase sign-up's network, until
// signedIn. Returns a failure to remove the saved sign-up.
func (self *apiSignUps) end(signUp *apiSignUp, result *NetworkCreateResult, err error) error {
	if self == nil || !signUp.waits || !networkCreateAnswerIsDefinitive(err) {
		return nil
	}
	if signUp.seedphrase && networkCreateMadeNetwork(result, err) {
		return nil
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if waiting := self.waitingWithLock(signUp.seedphrase); waiting == nil || waiting.Key != signUp.key {
		return nil
	}
	return self.setWaitingWithLock(signUp.seedphrase, nil)
}

// Ends the seedphrase sign-up that waits, if any: the app handed over byJwt,
// an account's token, so it has the sign-up's answer or went on without it.
// A token of the network the sign-up was sent from ends nothing, since the app
// had that account before. The other sign-up ends with its own answer. Returns
// a failure to remove the saved sign-up.
func (self *apiSignUps) signedIn(byJwt string) error {
	if self == nil {
		return nil
	}
	networkId := byJwtNetworkId(byJwt)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if networkId != "" {
		if waiting := self.waitingWithLock(true); waiting != nil && waiting.SentNetworkId == networkId {
			return nil
		}
	}
	return self.setWaitingWithLock(true, nil)
}

// Whether waiting can still resume at now: since its first request, less
// than ResumeTimeout has passed. A first request in the future (the clock
// moved back) cannot.
func (self *apiSignUps) liveAt(waiting *signUpRecord, now time.Time) bool {
	elapsed := now.Sub(time.UnixMilli(waiting.StartTimeMillis))
	return 0 <= elapsed && elapsed < self.resumeTimeout()
}

// How long a sign-up waits from its first request.
func (self *apiSignUps) resumeTimeout() time.Duration {
	return time.Duration(self.settings.ResumeTimeoutMillis) * time.Millisecond
}

// The sign-up waiting in the slot at now, as an app reads it; nil for none.
func (self *apiSignUps) pending(seedphrase bool) *PendingSignUp {
	if self == nil {
		return nil
	}
	now := self.now()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	waiting := self.waitingWithLock(seedphrase)
	if waiting == nil || !self.liveAt(waiting, now) {
		return nil
	}
	remaining := time.UnixMilli(waiting.StartTimeMillis).Add(self.resumeTimeout()).Sub(now)
	pending := &PendingSignUp{
		Seedphrase:           seedphrase,
		RemainingMillis:      max(1, remaining.Milliseconds()),
		StartTimeMillis:      waiting.StartTimeMillis,
		ProductUpdatesOptOut: waiting.ProductUpdatesOptOut,
		ReferralCode:         waiting.ReferralCode,
		HasBalanceCode:       waiting.HasBalanceCode,
		UserAuth:             waiting.UserAuth,
	}
	if !seedphrase {
		pending.NetworkName = waiting.NetworkName
	}
	return pending
}

// The sign-up waiting in the slot, nil for none. Caller holds stateLock.
func (self *apiSignUps) waitingWithLock(seedphrase bool) *signUpRecord {
	switch {
	case !seedphrase:
		return self.other
	case self.store != nil:
		// read each time, so a sign-out's removal holds
		if pending := self.store.readPendingSignUp(); pending != nil {
			return pending
		}
		// one the file could not keep
		return self.seedphrase
	default:
		return self.seedphrase
	}
}

// Puts pending in the slot, nil to empty it. Caller holds stateLock.
func (self *apiSignUps) setWaitingWithLock(seedphrase bool, pending *signUpRecord) error {
	switch {
	case !seedphrase:
		self.other = pending
		return nil
	case self.store != nil:
		err := self.store.writePendingSignUp(pending)
		// a sign-up the file could not keep waits in memory, until a write
		// succeeds
		self.seedphrase = nil
		if err != nil && pending != nil {
			self.seedphrase = pending
		}
		return err
	default:
		self.seedphrase = pending
		return nil
	}
}

// Whether args is a seedphrase sign-up, as the server reads one (model
// networkCreateWithSeedphraseSettings): no email or phone, no sign-in
// provider's token and no wallet. The server draws its network's name.
func networkCreateIsSeedphrase(args *NetworkCreateArgs) bool {
	return args.UserAuth == "" && args.AuthJwt == "" && args.WalletAuth == nil
}

// The sha-256, hex, of the request args makes: its json body, which the
// server's record is keyed by, without the network name of a seedphrase
// sign-up.
func networkCreateFingerprint(args *NetworkCreateArgs, seedphrase bool) (string, error) {
	request := *args
	if seedphrase {
		request.NetworkName = ""
	}
	body, err := json.Marshal(&request)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]), nil
}

// Whether result and err, the end of a sign-up call, are the network it made.
func networkCreateMadeNetwork(result *NetworkCreateResult, err error) bool {
	return err == nil && result != nil && result.Error == nil && result.Network != nil
}

// Whether err, the end of a sign-up call, is a definitive answer: the server
// answered a network or a refusal (a coded refusal reads as a result, nil
// here), or refused with a 4xx status and no result. An unknown outcome, a
// refusal before sending, the server's 503 and other server errors, which it
// does not record, and a failure without an answer keep the sign-up waiting.
func networkCreateAnswerIsDefinitive(err error) bool {
	if err == nil {
		return true
	}
	if ApiErrorKindFor(err) != ApiErrorKindFailed {
		return false
	}
	var statusError *connect.HttpStatusError
	return errors.As(err, &statusError) && statusError != nil &&
		http.StatusBadRequest <= statusError.StatusCode && statusError.StatusCode < http.StatusInternalServerError
}

// The seedphrase sign-up this LocalState keeps to resume, nil for none or for
// a file that cannot be read.
func (self *LocalState) readPendingSignUp() *signUpRecord {
	data, err := os.ReadFile(filepath.Join(self.localStorageDir, pendingSignUpFileName))
	if err != nil {
		return nil
	}
	var pending signUpRecord
	if json.Unmarshal(data, &pending) != nil || pending.Key == "" || pending.Fingerprint == "" {
		return nil
	}
	return &pending
}

// Keeps pending as the seedphrase sign-up to resume, or with nil removes it.
// The file is staged and renamed into place, so a crash leaves the old record
// or the new one.
func (self *LocalState) writePendingSignUp(pending *signUpRecord) error {
	path := filepath.Join(self.localStorageDir, pendingSignUpFileName)
	if pending == nil {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	data, err := json.Marshal(pending)
	if err != nil {
		return err
	}
	// made with LocalStorageFilePermissions
	temp, err := os.CreateTemp(self.localStorageDir, pendingSignUpFileName+".tmp-")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	_, writeErr := temp.Write(data)
	if err := errors.Join(writeErr, temp.Close()); err != nil {
		_ = os.Remove(tempPath)
		return err
	}
	if err := os.Rename(tempPath, path); err != nil {
		_ = os.Remove(tempPath)
		return err
	}
	return nil
}

// Keeps a seedphrase sign-up waiting to resume in localState, across a
// restart (api_sign_up_resume.go); nil keeps it in memory.
func (self *Api) setSignUpStore(localState *LocalState) {
	self.signUps.setStore(localState)
}

// PendingSignUp is the sign-up that waits to resume (B-5, SDK-A2): the
// seedphrase one when seedphrase is true, kept across a restart by the network
// space's api until SetByJwt takes its network's token, else the one with an
// email or phone, a sign-in provider or a wallet, kept in this process only
// while its outcome is unknown. Nil when none waits. While it waits, a
// NetworkCreate of the same request resumes it and is answered with what its
// first request did, the recovery phrase included: an app offers "Finish
// signing up" and holds its form to the values here.
func (self *Api) PendingSignUp(seedphrase bool) *PendingSignUp {
	return self.signUps.pending(seedphrase)
}
