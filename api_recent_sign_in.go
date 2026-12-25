//go:build !sidecar_page

package sdk

// The server's refusal that a new sign-in lifts: 403 with the code sign_in_again (server session/limited_sign_in.go).
// Every build of the sdk reads it: the api's failures (api_error_kind.go), the Team's pages and the browser's worker.

import (
	"encoding/json"
	"net/http"

	"github.com/urnetwork/connect"
)

// The server takes a recent sign-in for the route, and the credential is a limited one: nothing was done, the person
// stays signed in, and the same request goes once they signed in again (owner decision 1356).
const sidecarTeamCodeSignInAgain = "sign_in_again"

// Whether a refusal asks for a recent sign-in in the place of the limited one that was sent. Its code alone says so; its
// sentence may change.
func sidecarTeamAsksSignIn(status *connect.HttpStatusError) bool {
	refusal := struct {
		Code string `json:"code"`
	}{}
	return status.StatusCode == http.StatusForbidden && json.Unmarshal(status.Body, &refusal) == nil && refusal.Code == sidecarTeamCodeSignInAgain
}
