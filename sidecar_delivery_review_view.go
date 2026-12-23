//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_delivery_review_view.go -- one reading of an independent review
// that did not pass (DESIGN-UI T71), for both places that show one: the question
// it asks of a person who watches the run, and the request it leaves for a
// person who does not. A run's own verdict (T70) is SidecarThreadReviewView.
//
// Every text here is a model's or the run's own. It is shown and never read as
// an instruction, a link or a word of the app's. Nothing here decides: an
// answer goes to the run's question, or to SidecarApprovals.DecideDelivery with
// the item the person was shown.

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"
)

// How bad the reviewer says it is (SidecarDeliveryReview.Severity): none and
// minor pass, major and blocker do not. Keep these untyped so gomobile exports
// them on every app platform.
const (
	SidecarReviewSeverityNone    = "none"
	SidecarReviewSeverityMinor   = "minor"
	SidecarReviewSeverityMajor   = "major"
	SidecarReviewSeverityBlocker = "blocker"
)

// The answers a failed review's question takes, as the run reads them.
const (
	SidecarDeliveryAnswerStop       = "Stop"
	SidecarDeliveryAnswerSendAnyway = "Send anyway"
	SidecarDeliveryAnswerRetry      = "Retry"
)

const (
	// The core's own marks of the question: its id's start, and its title's
	// before it had fields.
	sidecarDeliveryQuestionPrefix   = "delivery_review/"
	sidecarDeliveryQuestionOldTitle = "Didn't pass review. "

	// The core's bounds of a verdict.
	sidecarReviewCriteriaCount      = 12
	sidecarReviewReasonCount        = 10
	sidecarReviewCriterionRuneCount = 200
	sidecarReviewFindingRuneCount   = 500
)

// Why the reviewer says so.
type SidecarDeliveryReason struct {
	Criterion string `json:"criterion"`
	Finding   string `json:"finding"`
	Evidence  string `json:"evidence"`
}

type SidecarDeliveryReasonList struct {
	exportedList[*SidecarDeliveryReason]
}

func NewSidecarDeliveryReasonList() *SidecarDeliveryReasonList {
	return &SidecarDeliveryReasonList{
		exportedList: *newExportedList[*SidecarDeliveryReason](),
	}
}

// A named value of an action.
type SidecarDeliveryField struct {
	// the core's name for it, such as recipients, for the app's words or as it
	// is
	Name  string `json:"name"`
	Value string `json:"value"`
}

type SidecarDeliveryFieldList struct {
	exportedList[*SidecarDeliveryField]
}

func NewSidecarDeliveryFieldList() *SidecarDeliveryFieldList {
	return &SidecarDeliveryFieldList{
		exportedList: *newExportedList[*SidecarDeliveryField](),
	}
}

// A long value of an action, such as a message's body.
type SidecarDeliverySection struct {
	Name  string      `json:"name"`
	Title string      `json:"title"`
	Lines *StringList `json:"lines"`
}

type SidecarDeliverySectionList struct {
	exportedList[*SidecarDeliverySection]
}

func NewSidecarDeliverySectionList() *SidecarDeliverySectionList {
	return &SidecarDeliverySectionList{
		exportedList: *newExportedList[*SidecarDeliverySection](),
	}
}

// Something the run wants to send or do.
type SidecarDeliveryAction struct {
	// the action's kind: mail_send, dns_set
	Kind     string                      `json:"kind"`
	Fields   *SidecarDeliveryFieldList   `json:"fields"`
	Sections *SidecarDeliverySectionList `json:"sections"`
	// a message's subject and its lines
	Subject string      `json:"subject"`
	Text    *StringList `json:"text"`
}

type SidecarDeliveryActionList struct {
	exportedList[*SidecarDeliveryAction]
}

func NewSidecarDeliveryActionList() *SidecarDeliveryActionList {
	return &SidecarDeliveryActionList{
		exportedList: *newExportedList[*SidecarDeliveryAction](),
	}
}

// A review, ready to draw.
type SidecarDeliveryReview struct {
	Passed bool `json:"passed"`
	// a SidecarReviewSeverity* value
	Severity string `json:"severity"`
	// the reviewer's model, "" where an older core does not say
	Model   string                     `json:"model"`
	Reasons *SidecarDeliveryReasonList `json:"reasons"`

	// on a question or a request: what waits for the person
	Actions *SidecarDeliveryActionList `json:"actions"`
	// what waits, whole, where it has no fields: shown instead of Actions
	ActionText string `json:"action_text"`
	// on a request: the run's result as the reviewer read it, and when the
	// request was made and is dropped, in unix milliseconds
	Result        *StringList `json:"result"`
	CreatedMillis int64       `json:"created_millis"`
	ExpiresMillis int64       `json:"expires_millis"`
}

func newSidecarDeliveryReview() *SidecarDeliveryReview {
	return &SidecarDeliveryReview{
		Reasons: NewSidecarDeliveryReasonList(),
		Actions: NewSidecarDeliveryActionList(),
		Result:  NewStringList(),
	}
}

// All of it as one text, which tells one review from another; "" for none.
func (self *SidecarDeliveryReview) encoding() string {
	if self == nil {
		return ""
	}
	encoded, err := json.Marshal(self)
	if err != nil {
		return ""
	}
	return string(encoded)
}

// The core's closed verdict (sidecar.HarnessReviewVerdict): exactly its
// members, within its bounds, and with reasons when it fails.
func newSidecarDeliveryVerdict(verdict sidecarJsonObject) *SidecarDeliveryReview {
	if !verdict.only("pass", "severity", "criteria", "reasons") {
		return nil
	}
	review := newSidecarDeliveryReview()
	if json.Unmarshal(verdict["pass"], &review.Passed) != nil || verdict.null("pass") {
		return nil
	}
	review.Severity, _ = verdict.text("severity")
	if !sidecarReviewSeverityFits(review.Severity, review.Passed) {
		return nil
	}
	var criteria []string
	if json.Unmarshal(verdict["criteria"], &criteria) != nil || len(criteria) == 0 || sidecarReviewCriteriaCount < len(criteria) ||
		slices.ContainsFunc(criteria, func(criterion string) bool { return !sidecarReviewTextFits(criterion, sidecarReviewCriterionRuneCount) }) {
		return nil
	}
	if !review.setReasons(verdict, true) {
		return nil
	}
	return review
}

func sidecarReviewSeverityFits(severity string, passed bool) bool {
	switch severity {
	case SidecarReviewSeverityNone, SidecarReviewSeverityMinor:
		return passed
	case SidecarReviewSeverityMajor, SidecarReviewSeverityBlocker:
		return !passed
	}
	return false
}

// Whether a text says something, in at most runeCount characters.
func sidecarReviewTextFits(text string, runeCount int) bool {
	return strings.TrimSpace(sidecarShownText(text)) != "" && utf8.RuneCountInString(text) <= runeCount
}

// The reasons of a verdict or a card. bounded is whether they are the model's
// own text: a card's is longer where the core escaped it.
func (self *SidecarDeliveryReview) setReasons(object sidecarJsonObject, bounded bool) bool {
	var encoded []json.RawMessage
	if json.Unmarshal(object["reasons"], &encoded) != nil || encoded == nil || sidecarReviewReasonCount < len(encoded) || !self.Passed && len(encoded) == 0 {
		return false
	}
	for _, one := range encoded {
		reason := newSidecarJsonObject(one)
		criterion, _ := reason.text("criterion")
		finding, _ := reason.text("finding")
		if !reason.only("criterion", "finding", "evidence") || bounded &&
			(!sidecarReviewTextFits(criterion, sidecarReviewCriterionRuneCount) || !sidecarReviewTextFits(finding, sidecarReviewFindingRuneCount)) {
			return false
		}
		shown := &SidecarDeliveryReason{
			Criterion: reason.shownText("criterion"),
			Finding:   reason.shownText("finding"),
			Evidence:  reason.shownText("evidence"),
		}
		if shown.Criterion == "" || shown.Finding == "" || shown.Evidence == "" {
			return false
		}
		self.Reasons.Add(shown)
	}
	return true
}

// The core's card of a failed review (sidecar.DeliveryReviewCard), nil for none
// or one that does not hold together: the screen then shows the core's text.
func newSidecarDeliveryCard(card sidecarJsonObject) *SidecarDeliveryReview {
	review := newSidecarDeliveryReview()
	review.Model = card.shownText("model")
	review.Severity, _ = card.text("severity")
	if review.Model == "" || !sidecarReviewSeverityFits(review.Severity, false) || !review.setReasons(card, false) {
		return nil
	}
	actions, ok := card.wholeObjects("actions")
	if !ok || len(actions) == 0 || !card.within("model", "severity", "reasons", "actions", "result", "created_millis", "expires_millis") {
		return nil
	}
	for _, one := range actions {
		action := newSidecarDeliveryAction(one, "name", "value", "title", "lines")
		if action == nil {
			return nil
		}
		review.Actions.Add(action)
	}
	review.Result.addAll(card.shownLines("result")...)
	review.CreatedMillis, _ = card.count("created_millis")
	review.ExpiresMillis, _ = card.count("expires_millis")
	return review
}

// One action, by the names its fields' and sections' members have. Nil for one
// with anything this version does not read: the person decides on all of it.
func newSidecarDeliveryAction(object sidecarJsonObject, name string, value string, title string, lines string) *SidecarDeliveryAction {
	fields, fieldsRead := object.wholeObjects("fields")
	sections, sectionsRead := object.wholeObjects("sections")
	if !fieldsRead || !sectionsRead || len(fields) == 0 || !object.within("kind", "fields", "sections", "subject", "text") {
		return nil
	}
	action := &SidecarDeliveryAction{
		Kind:     object.shownText("kind"),
		Fields:   NewSidecarDeliveryFieldList(),
		Sections: NewSidecarDeliverySectionList(),
		Subject:  object.shownText("subject"),
		Text:     NewStringList(),
	}
	for _, one := range fields {
		if _, ok := one.text(value); !ok || one.shownText(name) == "" || !one.only(name, value) {
			return nil
		}
		action.Fields.Add(&SidecarDeliveryField{Name: one.shownText(name), Value: one.shownText(value)})
	}
	for _, one := range sections {
		if !one.only(name, title, lines) || !one.linesFit(lines) {
			return nil
		}
		section := &SidecarDeliverySection{Name: one.shownText(name), Title: one.shownText(title), Lines: NewStringList()}
		section.Lines.addAll(one.shownLines(lines)...)
		action.Sections.Add(section)
	}
	if text, ok := object.text("text"); ok {
		if text != "" {
			action.Text.addAll(strings.Split(sidecarShownText(text), "\n")...)
		}
	} else if object.linesFit("text") {
		action.Text.addAll(object.shownLines("text")...)
	} else {
		return nil
	}
	if _, ok := object.text("subject"); action.Kind == "" || !ok && object.has("subject") {
		return nil
	}
	return action
}

// The question a failed review asks of the person who watches the run.
type SidecarDeliveryQuestion struct {
	// nil where the question holds no fields this version reads: Title is then
	// the whole of it
	Review *SidecarDeliveryReview `json:"review"`
	Title  string                 `json:"title"`
	// a retry is offered once
	CanRetry bool `json:"can_retry"`
}

// A run's question as a failed review's, nil for any other: one with another
// id, or with answers this version does not know, is shown as every question
// is.
func newSidecarDeliveryQuestion(request sidecarJsonObject) *SidecarDeliveryQuestion {
	id, _ := request.text("id")
	method, _ := request.text("method")
	var options []string
	if !strings.HasPrefix(id, sidecarDeliveryQuestionPrefix) || method != "select" || json.Unmarshal(request["options"], &options) != nil {
		return nil
	}
	canRetry := slices.Equal(options, []string{SidecarDeliveryAnswerStop, SidecarDeliveryAnswerSendAnyway, SidecarDeliveryAnswerRetry})
	if !canRetry && !slices.Equal(options, []string{SidecarDeliveryAnswerStop, SidecarDeliveryAnswerSendAnyway}) {
		return nil
	}
	title, _ := request.text("title")
	question := &SidecarDeliveryQuestion{
		Review:   newSidecarDeliveryCard(request.object("review")),
		Title:    sidecarShownText(title),
		CanRetry: canRetry,
	}
	if question.Review == nil {
		question.Review = newSidecarDeliveryReviewOfTitle(title)
	}
	return question
}

// The question of a core from before it had fields: its title is the verdict's
// JSON on one line, then each action's on its own.
func newSidecarDeliveryReviewOfTitle(title string) *SidecarDeliveryReview {
	encoded, ok := strings.CutPrefix(title, sidecarDeliveryQuestionOldTitle)
	if !ok {
		return nil
	}
	verdict, previews, _ := strings.Cut(encoded, "\n")
	review := newSidecarDeliveryVerdict(newSidecarJsonObject([]byte(verdict)))
	if review == nil || review.Passed || strings.TrimSpace(previews) == "" {
		return nil
	}
	for _, preview := range strings.Split(previews, "\n") {
		object := newSidecarJsonObject([]byte(preview))
		action := newSidecarDeliveryAction(object, "Name", "Value", "Title", "Lines")
		if action == nil {
			// all of it as it is, so that nothing the person decides on is left out
			review.Actions = NewSidecarDeliveryActionList()
			review.ActionText = sidecarShownText(previews)
			break
		}
		review.Actions.Add(action)
	}
	return review
}
