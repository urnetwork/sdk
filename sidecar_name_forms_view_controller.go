//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_name_forms_view_controller.go -- the two forms about a network name (DESIGN-NAMES.md sections 3 and 4;
// DESIGN-UI.md N6 and ur.io's /names): a claim by rights, and "Report this name". Each works signed in or not.
//
//   - A report says the same thing back for every name, one that nobody has included: that a name exists isn't told
//     here, nor what becomes of it.
//   - The forms ask for no identity document, photo, phone number, birth date or postal address, and the texts beside
//     the fields say so.
//   - A press is one claim, or one report: after a lost answer the same one is sent again and made once.
//
// Every method is safe for concurrent use.

import (
	"context"
	"net/mail"
	"slices"
	"strings"
	"unicode/utf8"
)

// ---- a claim by rights

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarNameRightsViewListener interface {
	NameRightsChanged()
}

// The fields of a claim by rights as they are typed. An app fills one and gives it to SetFields at each change.
type SidecarNameRightsFields struct {
	Name string `json:"name"`
	// a SidecarNameGround* value
	GroundId string `json:"ground_id"`
	Mark     string `json:"mark"`
	// with SidecarNameGroundRegistered
	MarkOffice string `json:"mark_office"`
	MarkNumber string `json:"mark_number"`
	// how and since when it is used, or who the person is
	Text string `json:"text"`
	// public pages, one to a line
	Links        string `json:"links"`
	ClaimantName string `json:"claimant_name"`
	// "" where they claim for themselves
	Represents   string `json:"represents"`
	ContactEmail string `json:"contact_email"`
	// the box "I've read who can see my claim"
	Accepted bool `json:"accepted"`
}

type SidecarNameRightsSnapshot struct {
	Version int64 `json:"version"`
	// a SidecarNameForm* value
	StateId string `json:"state_id"`
	// the first thing that is missing or wrong, for the line under its field; "" once it can go. A field is one of
	// name, mark, mark_office, mark_number, text, links, claimant_name, contact_email, accepted
	FieldId      string `json:"field_id"`
	FieldErrorId string `json:"field_error_id"`
	CanSend      bool   `json:"can_send"`
	ShowsMark    bool   `json:"shows_mark"`
	ShowsNumber  bool   `json:"shows_number"`
	ErrorId      string `json:"error_id"`
	ErrorMessage string `json:"error_message"`
	// when it can be tried again, with limit
	RetryAtMillis int64 `json:"retry_at_millis"`
	// with sent: the case, for Api.OpenSidecarNameCaseViewController where somebody is signed in. The mail to the
	// contact address has its link for everybody
	CaseId string `json:"case_id"`
}

type sidecarNameRightsState struct {
	step    string
	fields  SidecarNameRightsFields
	fieldId string
	errorId string
	err     *nameApiError
	caseId  string
}

type sidecarNameRightsSource interface {
	rights(ctx context.Context, args *nameApiRightsArgs) (string, error)
}

// The controller. Safe for concurrent use.
type SidecarNameRightsViewController struct {
	*sidecarView[sidecarNameRightsState]
	source   sidecarNameRightsSource
	settings *sidecarNamePageSettings
	locale   string
	random   func() (string, error)
	sends    sidecarViewSends
	// the goroutine's own: the press whose answer was lost
	lost *nameApiRightsArgs
}

// The form that claims a name by a mark, or as one's own name. locale is the app's language, for the mails about it.
func (self *Api) OpenSidecarNameRightsViewController(locale string) *SidecarNameRightsViewController {
	return newSidecarNameRightsViewController(self.ctx, &sidecarNameFormApi{api: self}, locale, defaultSidecarNamePageSettings())
}

func newSidecarNameRightsViewController(ctx context.Context, source sidecarNameRightsSource, locale string, settings *sidecarNamePageSettings) *SidecarNameRightsViewController {
	self := &SidecarNameRightsViewController{source: source, settings: settings, locale: locale, random: sidecarNameRandom}
	opening := sidecarNameRightsState{step: SidecarNameFormWriting}
	opening.check(settings)
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), opening, sidecarViewHooks[sidecarNameRightsState]{})
	return self
}

func (self *SidecarNameRightsViewController) AddListener(listener SidecarNameRightsViewListener) Sub {
	return self.listen(listener.NameRightsChanged)
}

// The fields as they are now.
func (self *SidecarNameRightsViewController) SetFields(fields *SidecarNameRightsFields) {
	if fields == nil {
		return
	}
	now := *fields
	self.SetFieldValues(now.Name, now.GroundId, now.Mark, now.MarkOffice, now.MarkNumber, now.Text, now.Links, now.ClaimantName, now.Represents, now.ContactEmail, now.Accepted)
}

// SetFields for a page and the C interface, which pass no object.
func (self *SidecarNameRightsViewController) SetFieldValues(
	name string, groundId string, mark string, markOffice string, markNumber string, text string, links string,
	claimantName string, represents string, contactEmail string, accepted bool,
) {
	now := SidecarNameRightsFields{
		Name: name, GroundId: groundId, Mark: mark, MarkOffice: markOffice, MarkNumber: markNumber, Text: text, Links: links,
		ClaimantName: claimantName, Represents: represents, ContactEmail: contactEmail, Accepted: accepted,
	}
	self.do(func() {
		if self.current().step == SidecarNameFormSending {
			return
		}
		if now != self.current().fields {
			self.lost = nil
		}
		self.change(func(state *sidecarNameRightsState) {
			state.step, state.fields, state.err = SidecarNameFormWriting, now, nil
			state.check(self.settings)
		})
	})
}

// Finds the first field that keeps the claim from going.
func (self *sidecarNameRightsState) check(settings *sidecarNamePageSettings) {
	fields := &self.fields
	self.fieldId, self.errorId = "", ""
	need := func(fieldId string, text string, maxLength int) {
		switch text = strings.TrimSpace(text); {
		case self.fieldId != "":
		case text == "":
			self.fieldId, self.errorId = fieldId, SidecarNameErrorMissing
		case maxLength < utf8.RuneCountInString(text):
			self.fieldId, self.errorId = fieldId, SidecarNameErrorLong
		}
	}
	need("name", fields.Name, sidecarNameFieldMaxLength)
	switch fields.GroundId {
	case SidecarNameGroundRegistered:
		need("mark", fields.Mark, sidecarNameFieldMaxLength)
		need("mark_office", fields.MarkOffice, sidecarNameFieldMaxLength)
		need("mark_number", fields.MarkNumber, sidecarNameFieldMaxLength)
	case SidecarNameGroundUnregistered:
		need("mark", fields.Mark, sidecarNameFieldMaxLength)
		need("text", fields.Text, settings.TextMaxLength)
		need("links", fields.Links, settings.TextMaxLength)
	case SidecarNameGroundLikeness:
		// the official page on which the case's token is to stand
		need("links", fields.Links, settings.TextMaxLength)
	default:
		need("ground", "", 1)
	}
	if self.fieldId == "" && settings.TextMaxLength < utf8.RuneCountInString(fields.Text) {
		self.fieldId, self.errorId = "text", SidecarNameErrorLong
	}
	if _, ok := sidecarNameLinks(fields.Links); self.fieldId == "" && !ok {
		self.fieldId, self.errorId = "links", SidecarNameErrorLink
	}
	need("claimant_name", fields.ClaimantName, sidecarNameFieldMaxLength)
	need("contact_email", fields.ContactEmail, sidecarNameFieldMaxLength)
	if self.fieldId == "" && !sidecarNameEmail(fields.ContactEmail) {
		self.fieldId, self.errorId = "contact_email", SidecarNameErrorEmail
	}
	if self.fieldId == "" && !fields.Accepted {
		self.fieldId, self.errorId = "accepted", SidecarNameErrorMissing
	}
}

const sidecarNameFieldMaxLength = 200

func sidecarNameEmail(text string) bool {
	text = strings.TrimSpace(text)
	address, err := mail.ParseAddress(text)
	return err == nil && address.Address == text && address.Name == ""
}

// Files the claim.
func (self *SidecarNameRightsViewController) Send() {
	self.do(func() {
		state := self.current()
		if state.step != SidecarNameFormWriting || state.fieldId != "" {
			return
		}
		args := self.lost
		if args == nil {
			actId, err := self.random()
			if err != nil {
				return
			}
			fields := state.fields
			links, _ := sidecarNameLinks(fields.Links)
			args = &nameApiRightsArgs{
				ActId: actId, Name: strings.TrimSpace(fields.Name), Ground: fields.GroundId, Text: strings.TrimSpace(fields.Text), Links: links,
				ClaimantName: strings.TrimSpace(fields.ClaimantName), Represents: strings.TrimSpace(fields.Represents),
				ContactEmail: strings.TrimSpace(fields.ContactEmail), Locale: self.locale, DisclosureVersion: SidecarNamesDisclosureVersion,
			}
			if fields.GroundId != SidecarNameGroundLikeness {
				args.Mark = strings.TrimSpace(fields.Mark)
			}
			if fields.GroundId == SidecarNameGroundRegistered {
				args.MarkOffice, args.MarkNumber = strings.TrimSpace(fields.MarkOffice), strings.TrimSpace(fields.MarkNumber)
			}
		}
		self.lost = nil
		self.change(func(state *sidecarNameRightsState) { state.step, state.err = SidecarNameFormSending, nil })
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (string, error) {
			return self.source.rights(ctx, args)
		}, func(caseId string, err error) {
			refusal := nameErrorOf(err)
			if refusal != nil && refusal.Code == SidecarNameErrorUnknown {
				self.lost = args
			}
			self.change(func(state *sidecarNameRightsState) {
				state.step, state.err, state.caseId = SidecarNameFormWriting, refusal, caseId
				if refusal == nil {
					state.step = SidecarNameFormSent
				}
			})
		})
	})
}

func (self *SidecarNameRightsViewController) GetSnapshot() *SidecarNameRightsSnapshot {
	return self.GetSnapshotSince(0)
}

func (self *SidecarNameRightsViewController) GetSnapshotSince(version int64) *SidecarNameRightsSnapshot {
	state, now, _ := self.since(version)
	snapshot := &SidecarNameRightsSnapshot{
		Version: now, StateId: state.step, FieldId: state.fieldId, FieldErrorId: state.errorId,
		CanSend:     state.step == SidecarNameFormWriting && state.fieldId == "",
		ShowsMark:   state.fields.GroundId == SidecarNameGroundRegistered || state.fields.GroundId == SidecarNameGroundUnregistered,
		ShowsNumber: state.fields.GroundId == SidecarNameGroundRegistered, CaseId: state.caseId,
	}
	if state.err != nil {
		snapshot.ErrorId, snapshot.ErrorMessage, snapshot.RetryAtMillis = state.err.Code, state.err.Message, state.err.RetryAtMillis
	}
	return snapshot
}

// ---- a report

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarNameReportViewListener interface {
	NameReportChanged()
}

type SidecarNameReportSnapshot struct {
	Version int64 `json:"version"`
	// a SidecarNameForm* value. Sent says the same for every name
	StateId string `json:"state_id"`
	// the name it is about, fixed where the form was opened on one
	Name      string `json:"name"`
	NameFixed bool   `json:"name_fixed"`
	// the SidecarNameReport* categories in their order, and the one chosen
	CategoryIds *StringList `json:"category_ids"`
	CategoryId  string      `json:"category_id"`
	LeftOver    int64       `json:"left_over"`
	// name, links or contact_email, and why it can't go; "" for none. Nothing is said of what is only missing
	FieldId      string `json:"field_id"`
	FieldErrorId string `json:"field_error_id"`
	CanSend      bool   `json:"can_send"`
	ErrorId      string `json:"error_id"`
	ErrorMessage string `json:"error_message"`
}

type sidecarNameReportState struct {
	step       string
	name       string
	fixed      bool
	categoryId string
	length     int
	accepted   bool
	fieldId    string
	errorId    string
	err        *nameApiError
}

type sidecarNameReportSource interface {
	report(ctx context.Context, args *nameApiReportArgs) error
}

// The controller. Safe for concurrent use.
type SidecarNameReportViewController struct {
	*sidecarView[sidecarNameReportState]
	source   sidecarNameReportSource
	settings *sidecarNamePageSettings
	placeId  string
	locale   string
	random   func() (string, error)
	sends    sidecarViewSends

	// the goroutine's own
	text  string
	links string
	email string
	lost  *nameApiReportArgs
}

var sidecarNameReportCategories = []string{
	SidecarNameReportImpersonation, SidecarNameReportPhishing, SidecarNameReportHate, SidecarNameReportOther,
}

// "Report this name". networkName is the one shown where the person tapped, "" to have it typed; placeId is a
// SidecarNameReportPlace* value; locale is the app's language.
func (self *Api) OpenSidecarNameReportViewController(networkName string, placeId string, locale string) *SidecarNameReportViewController {
	return newSidecarNameReportViewController(self.ctx, &sidecarNameFormApi{api: self}, networkName, placeId, locale, defaultSidecarNamePageSettings())
}

func newSidecarNameReportViewController(ctx context.Context, source sidecarNameReportSource, networkName string, placeId string, locale string, settings *sidecarNamePageSettings) *SidecarNameReportViewController {
	self := &SidecarNameReportViewController{source: source, settings: settings, placeId: placeId, locale: locale, random: sidecarNameRandom}
	networkName = strings.TrimSpace(networkName)
	opening := sidecarNameReportState{step: SidecarNameFormWriting, name: networkName, fixed: networkName != ""}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), opening, sidecarViewHooks[sidecarNameReportState]{})
	return self
}

func (self *SidecarNameReportViewController) AddListener(listener SidecarNameReportViewListener) Sub {
	return self.listen(listener.NameReportChanged)
}

// The name, where it isn't fixed.
func (self *SidecarNameReportViewController) SetName(text string) {
	self.write(func(state *sidecarNameReportState) {
		if !state.fixed {
			state.name = strings.TrimSpace(text)
		}
	})
}

func (self *SidecarNameReportViewController) SetCategory(categoryId string) {
	self.write(func(state *sidecarNameReportState) {
		if slices.Contains(sidecarNameReportCategories, categoryId) {
			state.categoryId = categoryId
		}
	})
}

// The text, public links one to a line, an address to hear the decision at ("" for none), and the box that says who reads it.
func (self *SidecarNameReportViewController) SetText(text string, links string, contactEmail string, accepted bool) {
	self.do(func() {
		self.text, self.links, self.email = text, links, strings.TrimSpace(contactEmail)
		self.write(func(state *sidecarNameReportState) {
			state.length, state.accepted = utf8.RuneCountInString(strings.TrimSpace(text)), accepted
		})
	})
}

func (self *SidecarNameReportViewController) write(write func(state *sidecarNameReportState)) {
	self.do(func() {
		if self.current().step != SidecarNameFormWriting {
			return
		}
		self.lost = nil
		self.change(func(state *sidecarNameReportState) {
			write(state)
			state.err, state.fieldId, state.errorId = nil, "", ""
			_, ok := sidecarNameLinks(self.links)
			switch {
			case sidecarNameFieldMaxLength < utf8.RuneCountInString(state.name):
				state.fieldId, state.errorId = "name", SidecarNameErrorLong
			case !ok:
				state.fieldId, state.errorId = "links", SidecarNameErrorLink
			case self.email != "" && !sidecarNameEmail(self.email):
				state.fieldId, state.errorId = "contact_email", SidecarNameErrorEmail
			}
		})
	})
}

func (self *sidecarNameReportState) canSend(settings *sidecarNamePageSettings) bool {
	return self.step == SidecarNameFormWriting && self.name != "" && self.categoryId != "" && self.accepted && self.fieldId == "" &&
		self.length <= settings.TextMaxLength
}

func (self *SidecarNameReportViewController) Send() {
	self.do(func() {
		state := self.current()
		if !state.canSend(self.settings) {
			return
		}
		args := self.lost
		if args == nil {
			actId, err := self.random()
			if err != nil {
				return
			}
			links, _ := sidecarNameLinks(self.links)
			args = &nameApiReportArgs{
				ActId: actId, Name: state.name, Category: state.categoryId, Text: strings.TrimSpace(self.text), Links: links, Place: self.placeId,
				ContactEmail: self.email, Locale: self.locale, DisclosureVersion: SidecarNamesDisclosureVersion,
			}
		}
		self.lost = nil
		self.change(func(state *sidecarNameReportState) { state.step, state.err = SidecarNameFormSending, nil })
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (struct{}, error) {
			return struct{}{}, self.source.report(ctx, args)
		}, func(_ struct{}, err error) {
			refusal := nameErrorOf(err)
			if refusal != nil && refusal.Code == SidecarNameErrorUnknown {
				self.lost = args
			}
			self.change(func(state *sidecarNameReportState) {
				state.step, state.err = SidecarNameFormWriting, refusal
				if refusal == nil {
					state.step = SidecarNameFormSent
				}
			})
		})
	})
}

func (self *SidecarNameReportViewController) GetSnapshot() *SidecarNameReportSnapshot {
	return self.GetSnapshotSince(0)
}

func (self *SidecarNameReportViewController) GetSnapshotSince(version int64) *SidecarNameReportSnapshot {
	state, now, _ := self.since(version)
	snapshot := &SidecarNameReportSnapshot{
		Version: now, StateId: state.step, Name: state.name, NameFixed: state.fixed, CategoryIds: sidecarStringListOf(sidecarNameReportCategories),
		CategoryId: state.categoryId, LeftOver: int64(self.settings.TextMaxLength - state.length), FieldId: state.fieldId, FieldErrorId: state.errorId,
		CanSend: state.canSend(self.settings),
	}
	if state.err != nil {
		snapshot.ErrorId, snapshot.ErrorMessage = state.err.Code, state.err.Message
	}
	return snapshot
}

type sidecarNameFormApi struct {
	api *Api
}

func (self *sidecarNameFormApi) rights(ctx context.Context, args *nameApiRightsArgs) (string, error) {
	result, err := nameApiPost(ctx, self.api, nameRouteRights, args, &nameApiDoneResult{})
	if err != nil {
		return "", err
	}
	return result.CaseId, nameRefusal(result.Error, nil)
}

func (self *sidecarNameFormApi) report(ctx context.Context, args *nameApiReportArgs) error {
	result, err := nameApiPost(ctx, self.api, nameRouteReport, args, &nameApiDoneResult{})
	if err != nil {
		return err
	}
	return nameRefusal(result.Error, nil)
}
