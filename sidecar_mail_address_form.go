//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_address_form.go -- a form that makes an address: Create your
// address and New inbox (DESIGN-UI.md B2, B9). A controller has one for each
// form it shows.
//
// The source decides what may be made. The form asks once the typing rests, an
// answer for an earlier name is dropped, and Create works only for the very name
// that was found free, which the source checks again as it makes it.
//
// An address that needs a person's approval is left to a second press of
// Create, for which the form holds the name. The approval makes it by itself
// only where the person asked for that before they pressed (QD-2011), and
// editing the name first withdraws it. Nothing is ever asked twice by itself.

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// What the name typed is (SidecarAddressForm.Check). Keep these untyped so
// gomobile exports them on every app platform.
const (
	// nothing is typed, or nothing was asked yet
	SidecarAddressCheckNone      = ""
	SidecarAddressCheckChecking  = "checking"
	SidecarAddressCheckAvailable = "available"
	SidecarAddressCheckTaken     = "taken"
	SidecarAddressCheckReserved  = "reserved"
	SidecarAddressCheckInvalid   = "invalid"
	// it cannot be made, for a reason this app does not know
	SidecarAddressCheckRefused = "refused"
	// it could not be checked
	SidecarAddressCheckFailed = "failed"
)

// What the last Create came to (SidecarAddressForm.Result). Keep these untyped
// so gomobile exports them on every app platform.
const (
	SidecarAddressResultNone = ""
	// a person has to approve it: nothing was made, and Create is pressed again
	// after
	SidecarAddressResultWaiting = "waiting"
	// a person has to approve it, and the approval makes it
	SidecarAddressResultOnApproval = "on_approval"
	SidecarAddressResultRefused    = "refused"
	// whether it was made is not known: the addresses are read again
	SidecarAddressResultUnknown = "unknown"
)

type SidecarAddressForm struct {
	// the name before the @
	Text string `json:"text"`
	// Rises when Text was set for the person and not by them: the app sets its
	// field to Text then, and at no other time.
	FillNumber int64 `json:"fill_number"`
	// "@" with the network's own domain, "" while that is not known
	Suffix string `json:"suffix"`
	// a SidecarAddressCheck* value, and why it failed
	Check        string `json:"check"`
	CheckErrorId string `json:"check_error_id"`
	// Create runs, or its address is about to show in the list
	Creating bool `json:"creating"`
	// a SidecarAddressResult* value, and why it was refused
	Result        string `json:"result"`
	ResultErrorId string `json:"result_error_id"`
	// Create works
	CanCreate bool `json:"can_create"`
}

// The most characters of a name before the @, the core's own bound.
const sidecarMailLocalPartMax = 64

// A name as it may be written: no capitals and no spaces. The source judges the
// rest. For a field to apply to what the person types, as they do.
func SidecarMailNameOf(text string) string {
	name := []rune{}
	for _, r := range strings.ToLower(text) {
		if !unicode.IsSpace(r) && len(name) < sidecarMailLocalPartMax {
			name = append(name, r)
		}
	}
	return string(name)
}

var (
	sidecarMailNameOther = &lazyRegexp{expression: `[^a-z0-9._-]+`}
	sidecarMailNameDots  = &lazyRegexp{expression: `\.{2,}`}
)

// A name to fill in from the person's profile name, "" where it gives none:
// accents dropped, other characters as dots. Only a suggestion, which is checked
// as any typed name is.
func sidecarMailSuggestedName(profileName string) string {
	name, _, _ := strings.Cut(strings.TrimSpace(profileName), "@")
	name = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.M, r) || r == '\'' || r == '\u2019' {
			return -1
		}
		return r
	}, norm.NFKD.String(name))
	name = sidecarMailNameOther.ReplaceAllString(strings.ToLower(name), ".")
	name = sidecarMailNameDots.ReplaceAllString(name, ".")
	name = strings.Trim(name, "._-")
	if sidecarMailLocalPartMax < len(name) {
		name = strings.TrimRight(name[:sidecarMailLocalPartMax], "._-")
	}
	return name
}

// What a source says of a name.
type sidecarDeskAddressCheck struct {
	// the whole address, "" where the network's domain is not known
	address   string
	available bool
	// taken, reserved or invalid
	reason string
}

// A form in a controller's state. The zero value is an empty one.
type sidecarAddressFormState struct {
	text          string
	fillNumber    int64
	suffix        string
	check         string
	checkErrorId  string
	creating      bool
	result        string
	resultErrorId string
	// the request that Create waits for, while result is waiting
	approvalId string
}

func (self *sidecarAddressFormState) canCreate() bool {
	return !self.creating && self.result != SidecarAddressResultOnApproval && self.check == SidecarAddressCheckAvailable
}

func (self *sidecarAddressFormState) snapshot() *SidecarAddressForm {
	return &SidecarAddressForm{
		Text:          self.text,
		FillNumber:    self.fillNumber,
		Suffix:        self.suffix,
		Check:         self.check,
		CheckErrorId:  self.checkErrorId,
		Creating:      self.creating,
		Result:        self.result,
		ResultErrorId: self.resultErrorId,
		CanCreate:     self.canCreate(),
	}
}

type sidecarAddressFormSettings struct {
	// How long the typing rests before a name is checked: 400 ms, about a check a
	// word, since each reads the network's addresses.
	CheckDelay time.Duration
	// How long a form waits for an address it made to show in the list: 10 s, the
	// longest a read of the book takes.
	ListTimeout time.Duration
	// How often a name that waits for an approval asks whether its member is signed
	// in still: 1 s, from memory alone.
	MemberInterval time.Duration
}

func defaultSidecarAddressFormSettings() *sidecarAddressFormSettings {
	return &sidecarAddressFormSettings{
		CheckDelay:     400 * time.Millisecond,
		ListTimeout:    10 * time.Second,
		MemberInterval: time.Second,
	}
}

// Where addresses are checked and made. Each call ends when its ctx does.
type sidecarAddressSource interface {
	checkAddress(ctx context.Context, localPart string) (*sidecarDeskAddressCheck, error)
	// Makes an address and answers it. With pending, one that needs an approval is
	// made by the approval, and pending is told the approval's id while it waits;
	// a source that cannot answers as with none, that it waits.
	createAddress(ctx context.Context, localPart string, pending func(approvalId string)) (string, error)
	sidecarMailApprovals
}

// What a form is made of.
type sidecarAddressFormConfig[S any] struct {
	source   sidecarAddressSource
	settings *sidecarAddressFormSettings
	// where the form is in the controller's state
	formOf func(state *S) *sidecarAddressFormState
	// Create answered, and may have made an address: the one it made, "" where it
	// made none or that is not known
	answered func(address string)
}

// A form of a controller. For the view's goroutine alone, as its methods are.
type sidecarAddressFormModel[S any] struct {
	sidecarAddressFormConfig[S]
	view *sidecarView[S]

	checks sidecarViewAsks
	sends  sidecarViewSends
	lists  sidecarViewAsks
	// the person typed, so nothing is filled in for them any more
	edited bool
	// counts each press of Create, and each reset: the answer of an earlier press
	// is dropped
	tryNumber int64
	// the approval that will make the address, "" for none
	approvalId string
	// what is done once that approval is withdrawn; nil while it is not being
	then        func()
	withdrawals sidecarViewSends
	// Create's answer, which came while its approval was being withdrawn; nil for
	// none
	ended func()
	// the address made that the list does not show yet, "" for none
	made string
}

func newSidecarAddressFormModel[S any](view *sidecarView[S], config sidecarAddressFormConfig[S]) *sidecarAddressFormModel[S] {
	return &sidecarAddressFormModel[S]{
		sidecarAddressFormConfig: config,
		view:                     view,
	}
}

func (self *sidecarAddressFormModel[S]) form() *sidecarAddressFormState {
	return self.formOf(self.view.current())
}

func (self *sidecarAddressFormModel[S]) change(change func(form *sidecarAddressFormState)) {
	self.view.change(func(state *S) {
		change(self.formOf(state))
	})
}

// The person typed.
func (self *sidecarAddressFormModel[S]) edit(text string) {
	name := SidecarMailNameOf(text)
	switch {
	case name == self.form().text && self.then == nil:
	case self.form().creating:
		self.restore()
	default:
		self.withdraw(func() {
			self.edited = true
			self.setText(name, false)
		})
	}
}

// Puts the name back that is on its way: it is the form's until its answer.
func (self *sidecarAddressFormModel[S]) restore() {
	self.change(func(form *sidecarAddressFormState) {
		form.fillNumber += 1
	})
}

// Fills a name in for the person, unless they typed or one is there already.
func (self *sidecarAddressFormModel[S]) suggest(name string) {
	if !self.edited && name != "" && self.form().text == "" {
		self.setText(name, true)
	}
}

func (self *sidecarAddressFormModel[S]) setText(name string, fill bool) {
	self.change(func(form *sidecarAddressFormState) {
		form.text = name
		form.result = SidecarAddressResultNone
		form.resultErrorId = ""
		if fill {
			form.fillNumber += 1
		}
	})
	self.ask(self.settings.CheckDelay)
}

func (self *sidecarAddressFormModel[S]) setSuffix(suffix string) {
	if suffix != "" {
		self.change(func(form *sidecarAddressFormState) {
			form.suffix = suffix
		})
	}
}

// Asks about the name again: the screen shows, or the last check failed.
func (self *sidecarAddressFormModel[S]) checkAgain() {
	if self.made != "" {
		// a wait for the list ended with the screen
		self.waitListed()
		return
	}
	form := self.form()
	if form.text != "" && form.check != SidecarAddressCheckAvailable && !form.creating {
		self.ask(0)
	}
}

func (self *sidecarAddressFormModel[S]) ask(delay time.Duration) {
	name := self.form().text
	self.checks.drop()
	self.change(func(form *sidecarAddressFormState) {
		form.checkErrorId = ""
		form.check = SidecarAddressCheckChecking
		if name == "" {
			form.check = SidecarAddressCheckNone
		}
	})
	if name == "" {
		return
	}
	sidecarViewAsk(self.view, &self.checks, func(ctx context.Context) (*sidecarDeskAddressCheck, error) {
		if err := sidecarViewWait(ctx, delay); err != nil {
			return nil, err
		}
		return self.source.checkAddress(ctx, name)
	}, func(check *sidecarDeskAddressCheck, err error) {
		self.change(func(form *sidecarAddressFormState) {
			if err != nil || check == nil {
				form.check = SidecarAddressCheckFailed
				form.checkErrorId = sidecarMailErrorIdOf(err)
				return
			}
			if _, domain, ok := strings.Cut(check.address, "@"); ok && domain != "" {
				form.suffix = "@" + domain
			}
			switch {
			case check.available:
				form.check = SidecarAddressCheckAvailable
			case check.reason == SidecarAddressCheckTaken || check.reason == SidecarAddressCheckReserved ||
				check.reason == SidecarAddressCheckInvalid:
				form.check = check.reason
			default:
				// a reason the app does not know is still a no
				form.check = SidecarAddressCheckRefused
			}
		})
	})
}

// Create, and Create again after an approval. finishOnApproval is the person's
// own choice for this name: the approval makes the address.
func (self *sidecarAddressFormModel[S]) create(finishOnApproval bool) {
	if !self.form().canCreate() {
		return
	}
	name := self.form().text
	waited := ""
	if form := self.form(); form.result == SidecarAddressResultWaiting {
		waited = form.approvalId
	}
	self.tryNumber += 1
	try := self.tryNumber
	self.change(func(form *sidecarAddressFormState) {
		form.creating = true
		form.result = SidecarAddressResultNone
		form.resultErrorId = ""
	})
	sidecarViewSend(self.view, &self.sends, func(ctx context.Context) (string, error) {
		ctx = sidecarMailPressed(ctx, waited)
		if !finishOnApproval {
			return self.source.createAddress(ctx, name, nil)
		}
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		return self.source.createAddress(ctx, name, func(approvalId string) {
			self.view.do(func() {
				self.wait(try, approvalId)
			})
			sidecarMailWatchApproval(ctx, self.settings.MemberInterval, self.view.checkMember, func() {
				self.source.withdrawApproval(approvalId)
			})
		})
	}, func(address string, err error) {
		if try != self.tryNumber || errors.Is(err, errSidecarViewLeft) {
			return
		}
		ended := func() {
			self.tryNumber += 1
			self.approvalId = ""
			self.end(address, err)
		}
		if self.then != nil {
			self.ended = ended
		} else {
			ended()
		}
	})
}

// The address waits for the approval that makes it.
func (self *sidecarAddressFormModel[S]) wait(try int64, approvalId string) {
	if try != self.tryNumber {
		sidecarMailWithdraw(self.source, approvalId)
		return
	}
	self.approvalId = approvalId
	self.change(func(form *sidecarAddressFormState) {
		form.creating = false
		form.result = SidecarAddressResultOnApproval
	})
}

func (self *sidecarAddressFormModel[S]) end(address string, err error) {
	if err == nil {
		// the form stays as it is until the list shows the address
		self.made = address
		self.change(func(form *sidecarAddressFormState) {
			form.creating = true
			form.result = SidecarAddressResultNone
		})
		self.waitListed()
		self.answered(address)
		return
	}
	var refusal *sidecarMailRefusal
	errors.As(err, &refusal)
	self.change(func(form *sidecarAddressFormState) {
		form.creating = false
		switch {
		case refusal != nil && refusal.approvalId != "":
			form.result = SidecarAddressResultWaiting
			form.approvalId = refusal.approvalId
		case refusal == nil || refusal.unknown:
			form.result = SidecarAddressResultUnknown
		default:
			form.result = SidecarAddressResultRefused
			form.resultErrorId = refusal.code
			if refusal.code == sidecarMailErrorTaken {
				form.check = SidecarAddressCheckTaken
			}
		}
	})
	self.answered("")
	if form := self.form(); form.result == SidecarAddressResultUnknown {
		// it is taken now where it was made
		self.ask(0)
	}
}

// Empties the form after a while, where the list does not show what was made.
func (self *sidecarAddressFormModel[S]) waitListed() {
	sidecarViewAsk(self.view, &self.lists, func(ctx context.Context) (bool, error) {
		return true, sidecarViewWait(ctx, self.settings.ListTimeout)
	}, func(passed bool, err error) {
		if err == nil {
			self.reset()
		}
	})
}

// The addresses were read: one that was made and shows now empties the form.
func (self *sidecarAddressFormModel[S]) listed(book *sidecarDeskBook) {
	if self.made == "" || book == nil {
		return
	}
	for _, address := range book.addresses {
		if strings.EqualFold(address.address, self.made) {
			self.reset()
			return
		}
	}
}

// Runs then once no approval makes the address any more; of a few asked for
// meanwhile, the last. None is run where the approval is used already: its answer
// is still this name's.
func (self *sidecarAddressFormModel[S]) withdraw(then func()) {
	if self.approvalId == "" {
		then()
		return
	}
	withdrawing := self.then != nil
	self.then = then
	if withdrawing {
		return
	}
	approvalId := self.approvalId
	sidecarViewSend(self.view, &self.withdrawals, func(ctx context.Context) (bool, error) {
		return self.source.withdrawApproval(approvalId), nil
	}, func(withdrawn bool, err error) {
		if self.approvalId != approvalId {
			// the member changed
			return
		}
		then, ended := self.then, self.ended
		self.then, self.ended = nil, nil
		if withdrawn {
			self.approvalId = ""
			self.tryNumber += 1
			then()
			return
		}
		self.restore()
		if ended != nil {
			ended()
		}
	})
}

// The member changed: the approval of theirs makes nothing any more.
func (self *sidecarAddressFormModel[S]) leave() {
	if self.approvalId != "" {
		sidecarMailWithdraw(self.source, self.approvalId)
		self.approvalId = ""
	}
	self.then = nil
	self.ended = nil
	self.tryNumber += 1
	self.made = ""
	self.edited = false
}

// Empties the form. A name whose approval is used already stays, until its
// answer.
func (self *sidecarAddressFormModel[S]) reset() {
	self.withdraw(func() {
		self.checks.drop()
		self.lists.drop()
		self.tryNumber += 1
		self.made = ""
		self.edited = false
		self.change(func(form *sidecarAddressFormState) {
			*form = sidecarAddressFormState{suffix: form.suffix, fillNumber: form.fillNumber + 1}
		})
	})
}
