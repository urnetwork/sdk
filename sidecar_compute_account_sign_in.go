//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_compute_account_sign_in.go -- the person's own sign-in, for what costs
// money (DESIGN-COMPUTE 14.3).
//
// Where a network keeps its files on its own devices, the service knows nobody by a
// device's token: it can't tell a person's device from an agent's. So no device buys
// there, and the account's own sign-in does, which the app presents for the person's
// press. Pay as you go takes that sign-in on every network.
//
// A desktop app holds none after a restart (api_account_sign_in.go). The sheet then
// says why it asks (Button.AccountSignInFirst), the press hands the app its account
// sign-in to open (SidecarComputeHandoffAccountSignIn), and once that is there the
// payment goes on. Only a press pays with the sign-in or asks for it. What the sheets
// read by themselves goes with it where the app holds one, and else with the device's
// token. A payment in a store's build has none of it: its store asks the person.

import (
	"context"
	"errors"
	"net/http"

	"github.com/urnetwork/connect"
)

// None is held here, or the service wants a newer one: signing in helps.
var errSidecarComputeAccountSignIn = &sidecarComputeActError{id: SidecarComputeErrorSignInAgain, refused: true}

// The account's own sign-in for this device's person in this device's network, ""
// for none. Never a client's token, and never an API key.
func (self *Api) computeAccountSignIn() string {
	byJwt := self.networkCredential()
	_, named := credentialNetworkId(byJwt)
	if _, ok := credentialMemberId(byJwt); !ok || !named || !isNetworkCredential(byJwt) {
		return ""
	}
	if claims, ok := unverifiedCredentialClaims(byJwt); !ok || claims["api_key_id"] != nil {
		return ""
	}
	if deviceByJwt := self.GetByJwt(); credentialNamesClient(deviceByJwt) && accountSignInFor(byJwt, deviceByJwt) != AccountSignInKept {
		return ""
	}
	return byJwt
}

// One request with byJwt alone, its answer's status and body, as the core's
// ComputePersonSend.
func (self *Api) computeSendAs(ctx context.Context, byJwt string, method string, path string, body []byte) (int, []byte, error) {
	var answer []byte
	var err error
	if method == http.MethodGet {
		answer, err = self.getHttpGetRaw()(ctx, self.apiUrl+path, byJwt)
	} else {
		answer, err = self.getHttpPostRaw()(ctx, self.apiUrl+path, body, byJwt)
	}
	var refused *connect.HttpStatusError
	switch {
	case errors.As(err, &refused):
		return refused.StatusCode, refused.Body, nil
	case err != nil:
		return 0, nil, err
	}
	return http.StatusOK, answer, nil
}

// Whether this build can ask for the account's sign-in, for a payment that no store
// takes. ur.io's page is signed in as the account itself.
func (self sidecarComputeBuild) asksAccount() bool {
	return self.direct && !self.page
}

// Whether pressing the button asks for the account's sign-in first.
func (self *sidecarComputePlansState) accountFirst() bool {
	return self.build.asksAccount() && self.guest != SidecarComputeGuestYes && self.catalog != nil && self.catalog.accountFirst
}

// Whether the plans show only after the account's sign-in: until a Sidecar is set up on this computer, the service tells
// its token nothing of what the network pays.
func (self *sidecarComputePlansState) readsAsAccount() bool {
	return self.build.asksAccount() && self.read.failed && self.read.errorId == SidecarComputeErrorSignInAgain
}

// Asks for the account's sign-in before the payment that was pressed. The sheet
// said why, or says so now and the next press opens it.
func (self *SidecarComputePlansViewController) askAccount(purchaseId int64, errorId string) {
	told := self.current().accountFirst() && errorId == SidecarComputeErrorNone
	self.movePurchase(purchaseId, func(state *sidecarComputePlansState, purchase *sidecarComputePurchase) {
		purchase.state = SidecarComputePurchaseAccountSignIn
		purchase.money = SidecarComputeMoneyNo
		purchase.errorId = errorId
		purchase.signedIn = false
		// one sign-in is for one thing
		state.paygo.wants, state.planChange.wants = "", ""
	})
	if told {
		self.handOff(sidecarComputeHandoff{kind: SidecarComputeHandoffAccountSignIn})
	}
}

// The service or this app wants the account's sign-in for the payment: nothing was
// bought, and the sheet asks for it.
func (self *SidecarComputePlansViewController) refusedAccount(purchaseId int64, err error) bool {
	if errorId, refused := sidecarComputeActErrorOf(err); !refused || errorId != SidecarComputeErrorSignInAgain || !self.current().build.asksAccount() {
		return false
	}
	self.askAccount(purchaseId, SidecarComputeErrorSignInAgain)
	return true
}

// The person pressed to sign in for the payment that waits, or to see the plans.
func (self *SidecarComputePlansViewController) proceedAccount() {
	if self.current().purchase.state != SidecarComputePurchaseAccountSignIn && self.source.holdsAccountSignIn() {
		self.refresh(true)
		return
	}
	if self.current().purchase.errorId == SidecarComputeErrorNone && self.source.holdsAccountSignIn() {
		// they did so elsewhere in the app meanwhile
		self.accountSignedIn()
		return
	}
	self.handOff(sidecarComputeHandoff{kind: SidecarComputeHandoffAccountSignIn})
}

// How the app's account sign-in went.
func (self *SidecarComputePlansViewController) accountHandoffDone(outcome string) {
	state := self.current()
	done := outcome == SidecarComputeOutcomeDone && self.source.holdsAccountSignIn()
	if state.paygo.wants != "" {
		if done {
			self.change(func(state *sidecarComputePlansState) {
				state.paygo.signInAgain = false
			})
			self.paygo.ask(true)
		} else {
			self.change(func(state *sidecarComputePlansState) {
				state.paygo.wants = ""
			})
		}
	}
	self.changeAccountDone(done)
	if done && state.readsAsAccount() {
		self.refresh(true)
	}
	if state.purchase.state != SidecarComputePurchaseAccountSignIn {
		return
	}
	switch {
	case done:
		self.accountSignedIn()
	case outcome == SidecarComputeOutcomeCancelled:
		self.finishPurchase(state.purchase.purchaseId, SidecarComputePurchaseNotPaid, SidecarComputeMoneyNo, SidecarComputeErrorNone)
	}
	// with any other answer the button still asks for it
}

func (self *SidecarComputePlansViewController) accountSignedIn() {
	self.movePurchase(self.current().purchase.purchaseId, func(_ *sidecarComputePlansState, purchase *sidecarComputePurchase) {
		purchase.signedIn = true
		purchase.errorId = SidecarComputeErrorNone
	})
	self.resume()
}

// Asks for the account's sign-in before what the person pressed of pay as you go:
// SidecarComputePaygoOn, SidecarComputePaygoOff or sidecarComputePaygoBilling. It
// opens by itself after it, and changes nothing until the person sends it.
func (self *SidecarComputePlansViewController) askPaygoAccount(wants string) {
	again := self.current().paygo.signInAgain
	self.change(func(state *sidecarComputePlansState) {
		state.paygo.clearAsk()
		state.paygo.wants, state.planChange.wants = wants, ""
		if state.purchase.state == SidecarComputePurchaseAccountSignIn {
			state.clearPurchase()
		}
	})
	if !again && self.source.holdsAccountSignIn() {
		self.paygo.ask(true)
		return
	}
	self.handOff(sidecarComputeHandoff{kind: SidecarComputeHandoffAccountSignIn})
}

// Goes on with what was pressed of pay as you go, once it was read as the account.
func (self *SidecarComputePlansViewController) paygoSignedIn(err error) {
	paygo := &self.current().paygo
	if paygo.wants == "" || !self.source.holdsAccountSignIn() || paygo.signInAgain || err == nil && paygo.meter != nil && paygo.meter.accountFirst {
		// the sign-in is still open
		return
	}
	wants := paygo.wants
	self.change(func(state *sidecarComputePlansState) {
		state.paygo.wants = ""
	})
	switch {
	case err != nil:
	case wants == sidecarComputePaygoBilling:
		self.openBilling()
	default:
		self.askPaygo(wants)
	}
}
