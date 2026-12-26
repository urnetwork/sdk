package sdk

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/urnetwork/connect"
)

// The server's refusal of a sign-in where the Team takes its provider's alone.
func teamSsoTestRefusal(repair string) error {
	body := `{"error":"Your team signs in through its IdP.","code":"team_sso_required"}`
	if repair != "" {
		body = `{"error":"Your team signs in through its IdP.","code":"team_sso_required","repair":{"token":"` + repair +
			`","network_id":"` + credentialTestNetworkId + `","network_name":"Example Team","expire_time":"2026-12-26T14:00:00Z"}}`
	}
	return &connect.HttpStatusError{StatusCode: http.StatusForbidden, Status: "403 Forbidden", Body: []byte(body)}
}

// Each sign-in of the person's own answers the Team's refusal in its result, and
// what repairs the provider stays in the Api, out of every text.
func TestTeamSsoRefusalReadsAsTheResultErrorOfEverySignIn(t *testing.T) {
	const word = "repair-word"
	api := newApi(t.Context(), nil, "https://api.example")
	defer api.Close()
	var refusal error
	api.setHttpPostRaw(func(context.Context, string, []byte, string) ([]byte, error) {
		return []byte(`{}`), refusal
	})
	type answer struct {
		code string
		text string
	}
	answers := make(chan answer, 1)
	signIns := map[string]func(){
		"/auth/login": func() {
			api.AuthLogin(&AuthLoginArgs{AuthJwt: "jwt", AuthJwtType: "google"}, connect.NewApiCallback(func(result *AuthLoginResult, err error) {
				a := answer{text: fmt.Sprint(err)}
				if result != nil && result.Error != nil {
					a = answer{code: result.Error.Code, text: fmt.Sprintf("%v %+v", err, result.Error)}
				}
				answers <- a
			}))
		},
		"/auth/login-with-password": func() {
			api.AuthLoginWithPassword(&AuthLoginWithPasswordArgs{UserAuth: "user@example.com", Password: "password"}, connect.NewApiCallback(func(result *AuthLoginWithPasswordResult, err error) {
				a := answer{text: fmt.Sprint(err)}
				if result != nil && result.Error != nil {
					a = answer{code: result.Error.Code, text: fmt.Sprintf("%v %+v", err, result.Error)}
				}
				answers <- a
			}))
		},
		"/auth/verify": func() {
			api.AuthVerify(&AuthVerifyArgs{UserAuth: "user@example.com", VerifyCode: "123456"}, connect.NewApiCallback(func(result *AuthVerifyResult, err error) {
				a := answer{text: fmt.Sprint(err)}
				if result != nil && result.Error != nil {
					a = answer{code: result.Error.Code, text: fmt.Sprintf("%v %+v", err, result.Error)}
				}
				answers <- a
			}))
		},
	}
	for route, signIn := range signIns {
		refusal = teamSsoTestRefusal(word)
		signIn()
		a := awaitSessionLimitTestResult(t, answers)
		if a.code != TeamSsoRequiredErrorCode || strings.Contains(a.text, word) {
			t.Fatalf("%s: %+v", route, a)
		}
		repair := api.GetTeamRepair()
		if repair == nil || repair.NetworkName != "Example Team" || repair.ExpireMillis == 0 || strings.Contains(fmt.Sprintf("%v %+v %#v", repair, repair, repair), word) {
			t.Fatalf("%s: the repair is %v", route, repair)
		}

		// a refusal without one leaves none, and so does the next sign-in
		refusal = teamSsoTestRefusal("")
		signIn()
		if a := awaitSessionLimitTestResult(t, answers); a.code != TeamSsoRequiredErrorCode || api.GetTeamRepair() != nil {
			t.Fatalf("%s: %+v with %v", route, a, api.GetTeamRepair())
		}
		refusal = teamSsoTestRefusal(word)
		signIn()
		awaitSessionLimitTestResult(t, answers)
		refusal = nil
		signIn()
		if awaitSessionLimitTestResult(t, answers); api.GetTeamRepair() != nil {
			t.Fatalf("%s: a repair outlived the sign-in after it", route)
		}
	}

	// another 403 stays as it is
	refusal = &connect.HttpStatusError{StatusCode: http.StatusForbidden, Body: []byte(`{"code":"other"}`)}
	signIns["/auth/login"]()
	if a := awaitSessionLimitTestResult(t, answers); a.code != "" || a.text == "<nil>" {
		t.Fatalf("another refusal read as %+v", a)
	}
}
