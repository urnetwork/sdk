//go:build !sidecar_page

package sdk

// sign_in_link.go -- a sign-in that arrives from outside the app asks before it
// signs in (owner 2026-12-18: "Yes, add the confirm").
//
// A link that another app or a web page opens can carry a sign-in: Android's
// ur://…?auth_code= and https://ur.io/c?auth_code= links, ur.io's own
// ?auth_code= landing, and a wallet bridge's sign-in return that no sign-in of
// the app's is waiting for. A sign-in from such a link puts the device in
// whatever network the link names, so the user decides.
//
// So the app exchanges what the link carries for its sign-in (the by_jwt of
// Api.AuthCodeLogin, or of a wallet sign-in), holds it in memory, and asks
// before it signs in with it (SignInLinkPromptFor):
//   - signed out: "Sign in to <network>?" (Sign in / Cancel);
//   - signed in to another network: the switch prompt, as before;
//   - signed in to the link's network: nothing changes and nothing is asked.
//
// Only a sign-in the app started itself, and matched to that attempt, signs in
// without the prompt: a wallet bridge return its waiting session proved, or a
// browser sign-in whose state and nonce are the attempt's
// (oauth_browser_sign_in.go). No app starts a hand-off that returns an auth
// code through a link, so every auth code link asks. An app that adds such a
// hand-off must match the return to its attempt the same way before it passes
// startedByApp.
//
// The prompt names the network from the exchanged sign-in's own network_name
// claim. The claims are read, not verified: the server verifies the token
// when the app signs in with it, and nothing is stored before the user agrees.

// What an app does with a sign-in that arrived through a link
// (SignInLinkPrompt.Action). Untyped, so gomobile exports them.
const (
	// the link's sign-in cannot be used (no token, or a token without a
	// network): the device stays as it is, and the app says the link did not
	// work
	SignInLinkActionInvalid = "invalid"
	// the device is signed in to the link's network already: nothing changes
	SignInLinkActionSameNetwork = "same_network"
	// signed out, and the app started this sign-in itself: sign in
	SignInLinkActionSignIn = "sign_in"
	// signed out, and the link came from outside the app: ask "Sign in to
	// <LinkNetworkName>?" and sign in only when the user agrees
	SignInLinkActionConfirmSignIn = "confirm_sign_in"
	// signed in to another network: ask before switching to the link's network
	// (sign out, then sign in), whoever started it
	SignInLinkActionConfirmSwitch = "confirm_switch"
)

// What to do with a sign-in that arrived through a link, and the names the
// prompt shows (SignInLinkPromptFor).
type SignInLinkPrompt struct {
	// one of the SignInLinkAction* values
	Action string `json:"action"`
	// the network the link signs in to; empty when the action is invalid
	LinkNetworkName string `json:"link_network_name"`
	// the network the device is signed in to now; empty when signed out
	CurrentNetworkName string `json:"current_network_name"`
}

// What to do with `linkByJwt`, the sign-in a link's auth code (or wallet
// return) was exchanged for, while the device holds `currentByJwt` ("" when
// signed out). `startedByApp`: the app started this sign-in and matched its
// return to that attempt; false for every link that arrives from outside.
//
// A current sign-in whose claims cannot be read counts as signed out: the
// link's sign-in still asks first. Reads the tokens' claims only, so it never
// signs anything in. Never nil.
func SignInLinkPromptFor(currentByJwt string, linkByJwt string, startedByApp bool) *SignInLinkPrompt {
	link, err := parseLocalByJwt(linkByJwt)
	if err != nil || link.NetworkId == nil || link.NetworkName == "" {
		return &SignInLinkPrompt{Action: SignInLinkActionInvalid}
	}
	prompt := &SignInLinkPrompt{LinkNetworkName: link.NetworkName}
	current, err := parseLocalByJwt(currentByJwt)
	if err != nil || current.NetworkId == nil {
		// signed out, or a sign-in this cannot read
		if startedByApp {
			prompt.Action = SignInLinkActionSignIn
		} else {
			prompt.Action = SignInLinkActionConfirmSignIn
		}
		return prompt
	}
	prompt.CurrentNetworkName = current.NetworkName
	if current.NetworkId.Cmp(link.NetworkId) == 0 {
		prompt.Action = SignInLinkActionSameNetwork
	} else {
		prompt.Action = SignInLinkActionConfirmSwitch
	}
	return prompt
}
