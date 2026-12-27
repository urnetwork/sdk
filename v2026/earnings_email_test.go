package sdk

import (
	"encoding/json"
	"testing"
)

// The row is not drawn before the server answered, nor for a network with no
// email login, which gets no earnings email; updating alone draws nothing.
func TestEarningsEmailViewIsNotDrawnWithoutAnEmailLogin(t *testing.T) {
	for _, setting := range []*EpochEarningsEmailResult{
		nil,
		{EmailLogin: false, EpochEarningsEmail: false},
		{EmailLogin: false, EpochEarningsEmail: true},
	} {
		for _, updating := range []bool{false, true} {
			if view := NewEarningsEmailView(setting, updating); *view != (EarningsEmailView{}) {
				t.Errorf("setting %+v updating %v: view %+v, want the row not drawn", setting, updating, view)
			}
		}
	}
}

// With an email login the switch is the server's setting, and waits while a
// change is on its way.
func TestEarningsEmailViewDrawsTheServersSetting(t *testing.T) {
	for _, c := range []struct {
		setting  *EpochEarningsEmailResult
		updating bool
		view     EarningsEmailView
	}{
		{setting: &EpochEarningsEmailResult{EmailLogin: true, EpochEarningsEmail: true}, updating: false, view: EarningsEmailView{Shown: true, Checked: true}},
		{setting: &EpochEarningsEmailResult{EmailLogin: true, EpochEarningsEmail: false}, updating: false, view: EarningsEmailView{Shown: true, Checked: false}},
		{setting: &EpochEarningsEmailResult{EmailLogin: true, EpochEarningsEmail: false}, updating: true, view: EarningsEmailView{Shown: true, Checked: false, Updating: true}},
	} {
		if view := NewEarningsEmailView(c.setting, c.updating); *view != c.view {
			t.Errorf("setting %+v updating %v: view %+v, want %+v", c.setting, c.updating, view, c.view)
		}
	}
}

// A change's refusal is its code; no answer, or a refusal with no code, reads
// as the change failing.
func TestEarningsEmailSetResultError(t *testing.T) {
	for _, c := range []struct {
		result *EpochEarningsEmailSetResult
		code   string
	}{
		{result: nil, code: EarningsEmailErrorFailed},
		{result: &EpochEarningsEmailSetResult{EmailLogin: true, EpochEarningsEmail: true}, code: ""},
		{result: &EpochEarningsEmailSetResult{Error: &EpochEarningsEmailSetError{}}, code: EarningsEmailErrorFailed},
		{result: &EpochEarningsEmailSetResult{Error: &EpochEarningsEmailSetError{Code: "no_email_login"}}, code: EarningsEmailErrorNoEmailLogin},
	} {
		if code := EarningsEmailSetResultError(c.result); code != c.code {
			t.Errorf("result %+v: code %q, want %q", c.result, code, c.code)
		}
	}
}

// The wire shapes are the server's (controller/epoch_earnings_email_setting.go):
// a change always names the switch, off too, and the answers read by their
// snake_case names.
func TestEpochEarningsEmailWireShape(t *testing.T) {
	for on, want := range map[bool]string{
		true:  `{"epoch_earnings_email":true}`,
		false: `{"epoch_earnings_email":false}`,
	} {
		body, err := json.Marshal(&EpochEarningsEmailSetArgs{EpochEarningsEmail: on})
		if err != nil {
			t.Fatal(err)
		}
		if string(body) != want {
			t.Errorf("args %s, want %s", body, want)
		}
	}

	var setting EpochEarningsEmailResult
	if err := json.Unmarshal([]byte(`{"email_login":true,"epoch_earnings_email":true}`), &setting); err != nil {
		t.Fatal(err)
	}
	if setting != (EpochEarningsEmailResult{EmailLogin: true, EpochEarningsEmail: true}) {
		t.Errorf("setting %+v", setting)
	}

	var refused EpochEarningsEmailSetResult
	if err := json.Unmarshal([]byte(`{"email_login":false,"epoch_earnings_email":false,"error":{"code":"no_email_login"}}`), &refused); err != nil {
		t.Fatal(err)
	}
	if refused.EmailLogin || refused.EpochEarningsEmail || refused.Error == nil || refused.Error.Code != EarningsEmailErrorNoEmailLogin {
		t.Errorf("refusal %+v", refused)
	}
}
