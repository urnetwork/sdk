//go:build !sidecar_page

package sdk

// The account Settings earnings email row, beside the product updates row
// (owner, 2026-12-09: "Keep it, add a toggle (Recommended)"). After each
// finalized epoch the server emails a network that earned its points, share
// and rank, at the admin's email login. The email carries a one-click
// unsubscribe link, and before this row the only way back in was support.
// The row's switch turns the email back on, or off
// (GET /preferences/epoch-earnings-email and
// POST /preferences/set-epoch-earnings-email).
//
// Every rule is here so the apps agree: whether the row is drawn, what the
// switch shows while a change is on its way, and which error a change ends
// with (NewEarningsEmailView, EarningsEmailSetResultError, and the account
// preferences view controller's UpdateEarningsEmail). The apps supply the
// words and the switch.

// Why a change of the earnings email row did not take (the view
// controller's error, EpochEarningsEmailSetError.Code).
const (
	// the network has no email login, so it gets no earnings email; nothing
	// changed, and the row is no longer drawn
	EarningsEmailErrorNoEmailLogin = "no_email_login"
	// the change did not reach the server; nothing changed
	EarningsEmailErrorFailed = "failed"
)

// EarningsEmailView is what the account Settings earnings email row shows.
type EarningsEmailView struct {
	// draw the row: the server serves the setting and the network signs in
	// with an email, where the earnings email goes. Not before the first
	// read, never for a network with no email login (it gets no earnings
	// email), and never from a server that predates the setting.
	Shown bool
	// the switch: the earnings email goes to the email login. It moves only
	// with the server's answer, so a failed change leaves it where it was.
	Checked bool
	// a change is on its way to the server; the switch waits for its answer
	Updating bool
}

// NewEarningsEmailView is the row for a setting the server answered, nil
// before the first answer, with updating true while a change is on its way.
func NewEarningsEmailView(setting *EpochEarningsEmailResult, updating bool) *EarningsEmailView {
	view := &EarningsEmailView{}
	if setting == nil || !setting.EmailLogin {
		return view
	}
	view.Shown = true
	view.Checked = setting.EpochEarningsEmail
	view.Updating = updating
	return view
}

// EarningsEmailSetResultError is a change's refusal (EarningsEmailError*), ""
// for none.
func EarningsEmailSetResultError(result *EpochEarningsEmailSetResult) string {
	if result == nil {
		return EarningsEmailErrorFailed
	}
	if result.Error == nil {
		return ""
	}
	if result.Error.Code == "" {
		return EarningsEmailErrorFailed
	}
	return result.Error.Code
}
