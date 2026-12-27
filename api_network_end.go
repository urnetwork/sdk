//go:build !sidecar_page

package sdk

// api_network_end.go -- the end of the person's place in a network that this API itself asked the server for: their account's
// or a Team's deletion (api_account_removal.go), or their leaving one (sidecar_team_leave_view_controller.go). Whoever keeps
// something of that network on this device hears it here, whichever page or app asked, and no app has to pass it on
// (sidecar_desktop_host_sign_out.go).

import (
	"errors"
	"net/http"

	"github.com/urnetwork/connect"
)

// One such request.
type apiNetworkEnd struct {
	// the sign-in that sent it. A secret: it goes into no log, error or file
	byJwt string
	// the Team's, as it was confirmed; "" for the person's own account
	teamNetworkId   string
	teamNetworkName string
}

// What became of it.
type apiNetworkEndOutcome int

const (
	// the server did it
	apiNetworkEndDone apiNetworkEndOutcome = iota
	// the server looked and did nothing: the network stands
	apiNetworkEndRefused
	// this request did nothing, and it says nothing of an earlier one: it wasn't sent, or the server took none or not its sign-in
	apiNetworkEndNotTaken
	// the answer was lost
	apiNetworkEndUnknown
)

type apiNetworkEndListener interface {
	// Before a deletion goes out, on the caller's goroutine. The rejection of its sign-in that follows can still be held.
	networkDeletionSent(deletion *apiNetworkEnd)
	// Before the caller hears. networkId is the network that the answer says is gone, "" where it names none.
	networkDeletionAnswered(deletion *apiNetworkEnd, outcome apiNetworkEndOutcome, networkId string)
	// The person left the Team that end names. Its sign-in is held until this returns.
	teamLeft(end *apiNetworkEnd)
}

func (self *Api) addNetworkEndListener(listener apiNetworkEndListener) Sub {
	id := self.networkEndListeners.Add(listener)
	return newSub(func() { self.networkEndListeners.Remove(id) })
}

func (self *Api) deletionSent(byJwt string, confirmation *teamDeletionConfirmation) *apiNetworkEnd {
	deletion := &apiNetworkEnd{byJwt: byJwt}
	if confirmation != nil {
		deletion.teamNetworkId, deletion.teamNetworkName = confirmation.NetworkId, confirmation.NetworkName
	}
	for _, listener := range self.networkEndListeners.Get() {
		connect.HandleError(func() { listener.networkDeletionSent(deletion) })
	}
	return deletion
}

// The server's answer to deletion, also one that came after the sign-in changed: the network is gone all the same.
func (self *Api) deletionAnswered(deletion *apiNetworkEnd, result *NetworkDeleteResult, err error) {
	outcome, networkId := deletion.outcomeOf(result, err)
	for _, listener := range self.networkEndListeners.Get() {
		connect.HandleError(func() { listener.networkDeletionAnswered(deletion, outcome, networkId) })
	}
}

func (self *apiNetworkEnd) outcomeOf(result *NetworkDeleteResult, err error) (outcome apiNetworkEndOutcome, networkId string) {
	var notSent *connect.RequestNotSentError
	var status *connect.HttpStatusError
	switch {
	case errors.As(err, &notSent), errors.As(err, &status) && (status.StatusCode == http.StatusUnauthorized || status.StatusCode == http.StatusTooManyRequests):
		return apiNetworkEndNotTaken, ""
	case status != nil && http.StatusBadRequest <= status.StatusCode && status.StatusCode < http.StatusInternalServerError:
		return apiNetworkEndRefused, ""
	case err != nil, result == nil:
		return apiNetworkEndUnknown, ""
	case result.Error != nil:
		return apiNetworkEndRefused, ""
	case self.teamNetworkId != "":
		return apiNetworkEndDone, self.teamNetworkId
	}
	answer := *result
	answer.checkPersonalNetwork(self.byJwt, false)
	return apiNetworkEndDone, answer.DeletedNetworkId
}

func (self *Api) leftTeam(byJwt string, networkId string, networkName string) {
	end := &apiNetworkEnd{byJwt: byJwt, teamNetworkId: networkId, teamNetworkName: networkName}
	for _, listener := range self.networkEndListeners.Get() {
		connect.HandleError(func() { listener.teamLeft(end) })
	}
}
