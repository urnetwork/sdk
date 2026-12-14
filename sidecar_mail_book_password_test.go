//go:build !ios_extension && !js && !ios && !android

// Covers generation through the native Book and its production lifecycle gate.

package sdk

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"regexp"
	"strings"
	"testing"
)

// Different policies apply to each request, and generation leaves the Book's change queue empty.
func TestMailBookGeneratesPasswordLocally(t *testing.T) {
	book := newTestMailBookPasswordOwner(t).Book()
	tests := []struct {
		name        string
		requestJson string
		patterns    []string
	}{
		{
			name:        "all classes",
			requestJson: `{"policy":{"length":24,"classes":["lowercase","uppercase","digits","symbols"]}}`,
			patterns:    []string{`^[!-~]{24}$`, `[a-z]`, `[A-Z]`, `[0-9]`, `[^a-zA-Z0-9]`},
		},
		{
			name:        "digits only",
			requestJson: `{"policy":{"length":8,"classes":["digits"]}}`,
			patterns:    []string{`^[0-9]{8}$`},
		},
	}
	for _, test := range tests {
		answerJson, err := book.GeneratePassword(test.requestJson)
		if err != nil {
			t.Fatalf("%s: generation failed: %v", test.name, err)
		}
		var answer sidecarMailBookPasswordAnswer
		if jsonv2.Unmarshal([]byte(answerJson), &answer, jsonv2.RejectUnknownMembers(true)) != nil {
			t.Fatalf("%s: expected only the generated password", test.name)
		}
		for _, pattern := range test.patterns {
			if !regexp.MustCompile(pattern).MatchString(answer.Password) {
				t.Errorf("%s: password failed requested policy pattern %s", test.name, pattern)
			}
		}
	}
	select {
	case <-book.changed:
		t.Fatal("password generation reported a change to the Book")
	default:
	}
}

// Malformed, ambiguous and extraneous fields are rejected without echoing input.
func TestMailBookRejectsMalformedPasswordRequest(t *testing.T) {
	book := newTestMailBookPasswordOwner(t).Book()
	for _, test := range []struct {
		name        string
		requestJson string
	}{
		{"missing policy", `{}`},
		{"null policy", `{"policy":null}`},
		{"missing length", `{"policy":{"classes":["lowercase"]}}`},
		{"null length", `{"policy":{"length":null,"classes":["lowercase"]}}`},
		{"missing classes", `{"policy":{"length":16}}`},
		{"null classes", `{"policy":{"length":16,"classes":null}}`},
		{"wrong length type", `{"policy":{"length":"16","classes":["lowercase"]}}`},
		{"wrong classes type", `{"policy":{"length":16,"classes":"lowercase"}}`},
		{"unexpected field", `{"policy":{"length":16,"classes":["lowercase"],"request-marker":true}}`},
		{"duplicate policy", `{"policy":{"length":16,"classes":["lowercase"]},"policy":{"length":18,"classes":["digits"]}}`},
		{"duplicate length", `{"policy":{"length":16,"length":18,"classes":["lowercase"]}}`},
		{"wrong field case", `{"policy":{"Length":16,"classes":["lowercase"]}}`},
		{"trailing value", `{"policy":{"length":16,"classes":["lowercase"]}} {}`},
	} {
		answerJson, err := book.GeneratePassword(test.requestJson)
		if answerJson != "" || !errors.Is(err, errSidecarMailBookRequest) || strings.Contains(err.Error(), "request-marker") {
			t.Errorf("%s: expected a generic malformed request error", test.name)
		}
	}
}

// Length and class values outside the core's policy yield a typed refusal with no password.
func TestMailBookRefusesInvalidPasswordPolicy(t *testing.T) {
	book := newTestMailBookPasswordOwner(t).Book()
	for _, test := range []struct {
		name        string
		requestJson string
	}{
		{"too short", `{"policy":{"length":3,"classes":["lowercase"]}}`},
		{"too long", `{"policy":{"length":65,"classes":["lowercase"]}}`},
		{"no classes", `{"policy":{"length":16,"classes":[]}}`},
		{"unknown class", `{"policy":{"length":16,"classes":["request-marker"]}}`},
		{"repeated class", `{"policy":{"length":16,"classes":["digits","digits"]}}`},
	} {
		answerJson, err := book.GeneratePassword(test.requestJson)
		testMailBookPasswordRefusal(t, test.name, answerJson, err, sidecarMailCodeInvalid)
	}
}

// One well-formed preview request.
const testMailBookPasswordRequest = `{"policy":{"length":16,"classes":["lowercase"]}}`

// A remote Book, a closed local Book and a local call past its timeout all fail closed.
func TestMailBookPasswordRequiresLiveLocalContext(t *testing.T) {
	remote := newTestSidecarMail(t, &sidecarMailRemoteBackend{}).Book()
	closedMail := newTestMailBookPasswordOwner(t)
	closed := closedMail.Book()
	closedMail.close()
	expiredMail := newTestMailBookPasswordOwner(t)
	expiredMail.settings.CallTimeout = 0
	expired := expiredMail.Book()
	for _, test := range []struct {
		name string
		book *SidecarMailBook
	}{
		{"remote", remote},
		{"missing client", newTestSidecarMail(t, &sidecarMailCoreBackend{}).Book()},
		{"closed", closed},
		{"expired", expired},
	} {
		answerJson, err := test.book.GeneratePassword(testMailBookPasswordRequest)
		testMailBookPasswordRefusal(t, test.name, answerJson, err, sidecarMailCodeUnavailable)
	}
}

// A close after a generator failure takes precedence over the earlier refusal.
func TestMailBookPasswordCancellationOverridesDrawError(t *testing.T) {
	mail := newTestSidecarMail(t, &sidecarMailCoreBackend{})
	ctx, cancel, err := mail.Book().callCtx()
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()

	drawAnswer := sidecarMailBookAnswerOf(errors.New("synthetic entropy failure"))
	mail.close()
	answerJson, err := sidecarMailBookPasswordJson(ctx, drawAnswer)
	message := testMailBookPasswordRefusal(t, "close after draw", answerJson, err, sidecarMailCodeUnavailable)
	if message != context.Canceled.Error() {
		t.Fatal("expected the call's current context error")
	}
}

// Runs a fixture during JSON encoding.
type testMailBookPasswordMarshaler func() ([]byte, error)

// Executes the fixture when the Book marshals its reply.
func (self testMailBookPasswordMarshaler) MarshalJSON() ([]byte, error) {
	return self()
}

// A close during JSON encoding withholds the serialized password.
func TestMailBookPasswordCancellationDuringMarshal(t *testing.T) {
	mail := newTestSidecarMail(t, &sidecarMailCoreBackend{})
	ctx, cancel, err := mail.Book().callCtx()
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()

	answer := testMailBookPasswordMarshaler(func() ([]byte, error) {
		mail.close()
		return jsonv2.Marshal(sidecarMailBookPasswordAnswer{Password: "synthetic password"})
	})
	answerJson, err := sidecarMailBookPasswordJson(ctx, answer)
	message := testMailBookPasswordRefusal(t, "close during marshal", answerJson, err, sidecarMailCodeUnavailable)
	if message != context.Canceled.Error() {
		t.Fatal("expected the call's current context error")
	}
}

// Checks the usual Book refusal fields and returns its message.
func testMailBookPasswordRefusal(t *testing.T, name string, answerJson string, err error, wantCode string) string {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: expected a Book refusal: %v", name, err)
	}
	var answer struct {
		Ok      bool   `json:"ok"`
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if jsonv2.Unmarshal([]byte(answerJson), &answer, jsonv2.RejectUnknownMembers(true)) != nil ||
		answer.Ok || answer.Code != wantCode || answer.Message == "" || strings.Contains(answerJson, "request-marker") {
		t.Fatalf("%s: expected a generic %s refusal", name, wantCode)
	}
	return answer.Message
}
