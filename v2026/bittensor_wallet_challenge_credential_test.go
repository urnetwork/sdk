package sdk

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"
)

// A payout wallet challenge (a connect session's) and an add challenge (an add
// session's) are issued only to the network whose credential asks for them
// (server POST /auth/wallet-challenge), and POST /sn/wallet and
// POST /auth/add-auth take no other. So the request names the purpose and
// carries the api's credential.
func TestBittensorNetworkChallengeRequestCarriesPurposeAndCredential(t *testing.T) {
	const credential = "synthetic-network-credential"
	type seen struct {
		authorization string
		purpose       string
	}
	requests := make(chan seen, 1)
	ctx, api := newTestApi(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/auth/wallet-challenge" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		var args map[string]any
		if err := json.Unmarshal(body, &args); err != nil {
			t.Errorf("body %q: %s", body, err)
		}
		purpose, _ := args["purpose"].(string)
		requests <- seen{authorization: r.Header.Get("Authorization"), purpose: purpose}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(bittensorTestChallenge())
	}))
	api.SetByJwt(credential)

	for _, purpose := range []string{BittensorWalletPurposeConnect, BittensorWalletPurposeAdd} {
		session := newBittensorTestSession(t, BittensorWalletTalisman, BittensorWalletPlatformWindows, purpose)
		result, err := api.AuthWalletChallengeSyncWithContext(ctx, session.ChallengeArgs(bittensorTestAliceSs58))
		if err != nil {
			t.Fatal(err)
		}
		if err := session.SetChallenge(result, bittensorTestNowMillis); err != nil {
			t.Fatal(err)
		}
		request := <-requests
		if request.purpose != purpose {
			t.Fatalf("the %s challenge request named purpose %q", purpose, request.purpose)
		}
		if request.authorization != "Bearer "+credential {
			t.Fatalf("the %s challenge request carried Authorization %q, want the api's credential", purpose, request.authorization)
		}
	}
}
