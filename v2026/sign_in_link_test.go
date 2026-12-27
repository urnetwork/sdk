package sdk

import (
	"testing"

	gojwt "github.com/golang-jwt/jwt/v5"
)

// A network sign-in token with the claims an exchanged auth code carries.
// Synthetic: test ids and names, signed with a test key.
func signInLinkTestByJwt(t *testing.T, claims gojwt.MapClaims) string {
	t.Helper()
	byJwt, err := gojwt.NewWithClaims(gojwt.SigningMethodHS256, claims).SignedString([]byte("synthetic-sign-in-link-key"))
	if err != nil {
		t.Fatal(err)
	}
	return byJwt
}

func signInLinkTestNetwork(t *testing.T, networkName string) (byJwt string, networkId *Id) {
	t.Helper()
	networkId = NewId()
	byJwt = signInLinkTestByJwt(t, gojwt.MapClaims{
		"network_id":   networkId.String(),
		"user_id":      NewId().String(),
		"network_name": networkName,
	})
	return
}

func signInLinkTestCheck(t *testing.T, prompt *SignInLinkPrompt, action string, linkNetworkName string, currentNetworkName string) {
	t.Helper()
	if prompt == nil {
		t.Fatal("no prompt")
	}
	if prompt.Action != action {
		t.Errorf("action %q, want %q", prompt.Action, action)
	}
	if prompt.LinkNetworkName != linkNetworkName {
		t.Errorf("link network %q, want %q", prompt.LinkNetworkName, linkNetworkName)
	}
	if prompt.CurrentNetworkName != currentNetworkName {
		t.Errorf("current network %q, want %q", prompt.CurrentNetworkName, currentNetworkName)
	}
}

// The root cause (owner 2026-12-18): an auth code link that a web page or
// another app opened signed a signed-out app in to the code's network with no
// question. It asks now, naming the network, and signs in only on Sign in.
func TestSignInLinkFromOutsideAsksBeforeSigningInWhileSignedOut(t *testing.T) {
	link, _ := signInLinkTestNetwork(t, "synthetic-link-network")
	signInLinkTestCheck(t, SignInLinkPromptFor("", link, false), SignInLinkActionConfirmSignIn, "synthetic-link-network", "")
}

// A stored sign-in the app cannot read used to let the link sign in without
// the switch prompt (Android: "local byJwt parse failed"). It asks too.
func TestSignInLinkFromOutsideAsksWhenTheCurrentSignInCannotBeRead(t *testing.T) {
	link, _ := signInLinkTestNetwork(t, "synthetic-link-network")
	for _, current := range []string{
		"not-a-token",
		// readable, with no network
		signInLinkTestByJwt(t, gojwt.MapClaims{"user_id": NewId().String()}),
	} {
		prompt := SignInLinkPromptFor(current, link, false)
		signInLinkTestCheck(t, prompt, SignInLinkActionConfirmSignIn, "synthetic-link-network", "")
	}
}

// Signed in to another network, a link asks to switch, as it did before, and
// so does a sign-in the app started.
func TestSignInLinkToAnotherNetworkAsksToSwitch(t *testing.T) {
	current, _ := signInLinkTestNetwork(t, "synthetic-current-network")
	link, _ := signInLinkTestNetwork(t, "synthetic-link-network")
	for _, startedByApp := range []bool{false, true} {
		prompt := SignInLinkPromptFor(current, link, startedByApp)
		signInLinkTestCheck(t, prompt, SignInLinkActionConfirmSwitch, "synthetic-link-network", "synthetic-current-network")
	}
}

// Signed in to the link's network already: nothing changes, nothing is asked.
func TestSignInLinkToTheSameNetworkChangesNothing(t *testing.T) {
	networkId := NewId()
	current := signInLinkTestByJwt(t, gojwt.MapClaims{
		"network_id":   networkId.String(),
		"user_id":      NewId().String(),
		"network_name": "synthetic-network",
	})
	// another sign-in of the same network, its id in another case
	link := signInLinkTestByJwt(t, gojwt.MapClaims{
		"network_id":   upperHex(networkId.String()),
		"user_id":      NewId().String(),
		"network_name": "synthetic-network",
	})
	prompt := SignInLinkPromptFor(current, link, false)
	signInLinkTestCheck(t, prompt, SignInLinkActionSameNetwork, "synthetic-network", "synthetic-network")
}

// A sign-in the app started and matched to its attempt signs a signed-out
// app in without the prompt.
func TestSignInLinkStartedByTheAppSignsInWhileSignedOut(t *testing.T) {
	link, _ := signInLinkTestNetwork(t, "synthetic-link-network")
	signInLinkTestCheck(t, SignInLinkPromptFor("", link, true), SignInLinkActionSignIn, "synthetic-link-network", "")
}

// A link whose sign-in has no network, or is not a token, never signs in and
// leaves the current sign-in as it is.
func TestSignInLinkThatCannotBeUsedIsInvalid(t *testing.T) {
	current, _ := signInLinkTestNetwork(t, "synthetic-current-network")
	links := []string{
		"",
		"not-a-token",
		signInLinkTestByJwt(t, gojwt.MapClaims{"user_id": NewId().String(), "network_name": "synthetic-link-network"}),
		signInLinkTestByJwt(t, gojwt.MapClaims{"network_id": NewId().String(), "user_id": NewId().String()}),
		signInLinkTestByJwt(t, gojwt.MapClaims{"network_id": 7, "network_name": "synthetic-link-network"}),
	}
	for i, link := range links {
		for _, byJwt := range []string{"", current} {
			for _, startedByApp := range []bool{false, true} {
				prompt := SignInLinkPromptFor(byJwt, link, startedByApp)
				if prompt == nil || prompt.Action != SignInLinkActionInvalid || prompt.LinkNetworkName != "" {
					t.Errorf("link %d (signed in %t, started by app %t): %+v, want invalid", i, byJwt != "", startedByApp, prompt)
				}
			}
		}
	}
}

func upperHex(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'a' <= c && c <= 'f' {
			b[i] = c - 'a' + 'A'
		}
	}
	return string(b)
}
