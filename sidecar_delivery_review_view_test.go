//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/urnetwork/connect"
)

const (
	testReviewVerdict = `{"pass":false,"severity":"major","criteria":["sources"],` +
		`"reasons":[{"criterion":"sources","finding":"One figure has no source","evidence":"line 4"}]}`
	testReviewOldPreview = `{"kind":"mail_send","fields":[{"Name":"recipients","Value":"a@example.test, b@example.test"}],` +
		`"sections":[{"Name":"send.text","Title":"The message","Lines":["one","two"]}],"subject":"Release notes","text":"Hello\nWorld"}`
	testReviewCard = `{"model":"synthetic-reviewer","severity":"major",` +
		`"reasons":[{"criterion":"sources","finding":"One figure has no source","evidence":"line 4"}],` +
		`"actions":[{"kind":"mail_send","fields":[{"name":"recipients","value":"a@example.test, b@example.test"}],` +
		`"sections":[{"name":"send.text","title":"The message","lines":["one","two"]}],"subject":"Release notes","text":["Hello","World"]}],` +
		`"result":["All done"],"created_millis":1800000000000,"expires_millis":1800604800000}`
)

func testReviewQuestion(title string, more string) *SidecarDeliveryQuestion {
	encoded, err := json.Marshal(title)
	if err != nil {
		panic(err)
	}
	return newSidecarDeliveryQuestion(newSidecarJsonObject([]byte(
		`{"id":"delivery_review/1","method":"select","options":["Stop","Send anyway","Retry"],"title":` + string(encoded) + more + `}`)))
}

func testCheckReviewActions(t *testing.T, review *SidecarDeliveryReview) {
	t.Helper()
	if review == nil || review.Passed || review.Severity != SidecarReviewSeverityMajor || review.Reasons.Len() != 1 || review.Actions.Len() != 1 {
		t.Fatalf("review: %+v", review)
	}
	connect.AssertEqual(t, SidecarDeliveryReason{Criterion: "sources", Finding: "One figure has no source", Evidence: "line 4"}, *review.Reasons.Get(0))
	action := review.Actions.Get(0)
	connect.AssertEqual(t, "mail_send", action.Kind)
	connect.AssertEqual(t, SidecarDeliveryField{Name: "recipients", Value: "a@example.test, b@example.test"}, *action.Fields.Get(0))
	connect.AssertEqual(t, "Release notes", action.Subject)
	connect.AssertEqual(t, []string{"Hello", "World"}, action.Text.getAll())
	connect.AssertEqual(t, []string{"one", "two"}, action.Sections.Get(0).Lines.getAll())
}

func TestDeliveryVerdictIsReadWhole(t *testing.T) {
	read := func(verdict string) *SidecarDeliveryReview {
		return newSidecarDeliveryVerdict(newSidecarJsonObject([]byte(verdict)))
	}
	if review := read(testReviewVerdict); review == nil || review.Passed || review.Reasons.Len() != 1 {
		t.Fatalf("review: %+v", review)
	}
	passed := read(`{"pass":true,"severity":"minor","criteria":["sources"],"reasons":[]}`)
	if passed == nil || !passed.Passed || passed.Severity != SidecarReviewSeverityMinor {
		t.Fatalf("passed: %+v", passed)
	}

	reason := `{"criterion":"sources","finding":"f","evidence":"e"}`
	verdict := func(pass string, severity string, criteria string, reasons string) string {
		return fmt.Sprintf(`{"pass":%s,"severity":%q,"criteria":%s,"reasons":%s}`, pass, severity, criteria, reasons)
	}
	many := func(one string, count int) string {
		return "[" + strings.Repeat(one+",", count-1) + one + "]"
	}
	for name, encoded := range map[string]string{
		"a pass with a blocker":        verdict("true", "blocker", `["a"]`, `[]`),
		"a failure with no severity":   verdict("false", "none", `["a"]`, `[`+reason+`]`),
		"another severity":             verdict("false", "bad", `["a"]`, `[`+reason+`]`),
		"a failure with no reasons":    verdict("false", "major", `["a"]`, `[]`),
		"no list of reasons":           verdict("true", "none", `["a"]`, `null`),
		"no word on whether it passed": verdict("null", "none", `["a"]`, `[]`),
		"no criteria":                  verdict("true", "none", `[]`, `[]`),
		"too many criteria":            verdict("true", "none", many(`"a"`, 13), `[]`),
		"a criterion too long":         verdict("true", "none", `["`+strings.Repeat("a", 201)+`"]`, `[]`),
		"too many reasons":             verdict("false", "major", `["a"]`, many(reason, 11)),
		"a finding too long":           verdict("false", "major", `["a"]`, `[{"criterion":"a","finding":"`+strings.Repeat("f", 501)+`","evidence":"e"}]`),
		"a reason with no evidence":    verdict("false", "major", `["a"]`, `[{"criterion":"a","finding":"f","evidence":" "}]`),
		"a member more":                `{"pass":true,"severity":"none","criteria":["a"],"reasons":[],"note":"x"}`,
		"a member less":                `{"pass":true,"severity":"none","criteria":["a"]}`,
		"no verdict":                   `null`,
	} {
		if review := read(encoded); review != nil {
			t.Fatalf("%s: %+v", name, review)
		}
	}
	// a criterion is counted in characters, as the core counts it
	if read(verdict("true", "none", `["`+strings.Repeat("é", 200)+`"]`, `[]`)) == nil {
		t.Fatal("a criterion of 200 characters was refused")
	}
}

func TestDeliveryQuestionReadsTheFieldsAndTheOldTitleAlike(t *testing.T) {
	question := testReviewQuestion("Didn't pass review\nsources", `,"review":`+testReviewCard)
	if question == nil || !question.CanRetry {
		t.Fatalf("question: %+v", question)
	}
	testCheckReviewActions(t, question.Review)
	connect.AssertEqual(t, "synthetic-reviewer", question.Review.Model)

	old := testReviewQuestion("Didn't pass review. "+testReviewVerdict+"\n"+testReviewOldPreview, "")
	testCheckReviewActions(t, old.Review)
	connect.AssertEqual(t, "", old.Review.Model)
	connect.AssertEqual(t, "", old.Review.ActionText)
}

// Whatever cannot be shown as fields is shown as it came: the person decides on
// all of it.
func TestDeliveryQuestionLeavesNothingOut(t *testing.T) {
	for _, previews := range []string{
		"send the mail",
		testReviewOldPreview + "\nand one more",
		strings.Replace(testReviewOldPreview, `"subject"`, `"attachment":"x","subject"`, 1),
		strings.Replace(testReviewOldPreview, `"fields":[`, `"fields":["c@example.test",`, 1),
		strings.Replace(testReviewOldPreview, `"Name":"recipients"`, `"Name":"recipients","Hidden":"c@example.test"`, 1),
		strings.Replace(testReviewOldPreview, `["one","two"]`, `["one",2]`, 1),
		strings.Replace(testReviewOldPreview, `"Release notes"`, `7`, 1),
	} {
		question := testReviewQuestion("Didn't pass review. "+testReviewVerdict+"\n"+previews, "")
		if question.Review == nil || question.Review.Actions.Len() != 0 || question.Review.ActionText != previews {
			t.Fatalf("%q: %+v", previews, question.Review)
		}
	}
	for _, title := range []string{
		"Didn't pass review. " + testReviewVerdict,
		"Didn't pass review. not a verdict\n" + testReviewOldPreview,
		"Didn't pass review. " + strings.Replace(testReviewVerdict, `"major"`, `"minor"`, 1) + "\n" + testReviewOldPreview,
		"Something else",
	} {
		question := testReviewQuestion(title, "")
		if question == nil || question.Review != nil || question.Title != title {
			t.Fatalf("%q: %+v", title, question)
		}
	}
}

func TestDeliveryQuestionIsNoOtherQuestion(t *testing.T) {
	request := func(id string, method string, options string) *SidecarDeliveryQuestion {
		return newSidecarDeliveryQuestion(newSidecarJsonObject([]byte(
			fmt.Sprintf(`{"id":%q,"method":%q,"options":%s,"title":"t"}`, id, method, options))))
	}
	if question := request("delivery_review/1", "select", `["Stop","Send anyway"]`); question == nil || question.CanRetry {
		t.Fatalf("question: %+v", question)
	}
	for _, question := range []*SidecarDeliveryQuestion{
		request("ask/1", "select", `["Stop","Send anyway"]`),
		request("delivery_review/1", "confirm", `["Stop","Send anyway"]`),
		request("delivery_review/1", "select", `["Send anyway","Stop"]`),
		request("delivery_review/1", "select", `["Stop","Send anyway","Retry","Always"]`),
		request("delivery_review/1", "select", `null`),
		newSidecarDeliveryQuestion(nil),
	} {
		if question != nil {
			t.Fatalf("question: %+v", question)
		}
	}
}

func TestDeliveryCardHoldsWhatTheRequestShows(t *testing.T) {
	review := newSidecarDeliveryCard(newSidecarJsonObject([]byte(testReviewCard)))
	testCheckReviewActions(t, review)
	connect.AssertEqual(t, []string{"All done"}, review.Result.getAll())
	connect.AssertEqual(t, int64(1_800_000_000_000), review.CreatedMillis)
	connect.AssertEqual(t, int64(1_800_604_800_000), review.ExpiresMillis)
	for name, encoded := range map[string]string{
		"none":                ``,
		"null":                `null`,
		"no model":            strings.Replace(testReviewCard, `"synthetic-reviewer"`, `""`, 1),
		"a passed one":        strings.Replace(testReviewCard, `"major"`, `"minor"`, 1),
		"nothing waiting":     strings.Replace(testReviewCard, `"actions"`, `"action"`, 1),
		"a member more":       strings.Replace(testReviewCard, `"result"`, `"attachment":"x","result"`, 1),
		"an entry less":       strings.Replace(testReviewCard, `"fields":[`, `"fields":[7,`, 1),
		"an action not named": strings.Replace(testReviewCard, `"mail_send"`, `""`, 1),
	} {
		if review := newSidecarDeliveryCard(newSidecarJsonObject([]byte(encoded))); review != nil {
			t.Fatalf("%s: %+v", name, review)
		}
	}
}
