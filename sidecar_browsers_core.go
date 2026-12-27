//go:build !ios_extension && !js

package sdk

// sidecar_browsers_core.go -- where the browsers that may ask Burner for a login are
// read and changed (sidecar_browsers_view_controller.go): `ur daemon`'s, also the one
// in this app's own process, or a Mac app's own (sidecar_browsers_app.go). A phone serves
// no browser.

import (
	"context"
	"os"
	"runtime"
)

// ur daemon's methods, each the person's own act (the root's mail_browser_wire.go).
const (
	sidecarControlMethodMailBrowsers       = "mail.browsers"
	sidecarControlMethodMailBrowsersAllow  = "mail.browsers.allow"
	sidecarControlMethodMailBrowsersRefuse = "mail.browsers.refuse"
	sidecarControlMethodMailBrowsersRemove = "mail.browsers.remove"
)

// The event of a browser that asks, or of lists that changed.
const sidecarControlEventKindBrowserWaiting = "browser_waiting"

type sidecarControlMailBrowsersParams struct {
	sidecarControlMailScope
	Id string `json:"id,omitempty"`
}

type sidecarControlMailBrowser struct {
	Id       string `json:"id"`
	Name     string `json:"name"`
	PairedMs int64  `json:"paired_ms,omitempty"`
	UsedMs   int64  `json:"used_ms,omitempty"`
	Code     string `json:"code,omitempty"`
	UntilMs  int64  `json:"until_ms,omitempty"`
}

type sidecarControlMailBrowsersReply struct {
	Browsers *[]*sidecarControlMailBrowser `json:"browsers"`
	Waiting  *[]*sidecarControlMailBrowser `json:"waiting"`
	sidecarControlUnlockRefusal
}

// The browsers that may ask Burner for a login (sidecar_browsers_view_controller.go),
// for the member signed in to api. An app holds it open while it runs, for the question
// whether a browser may, and another with the page.
func (self *Sidecar) OpenBrowsersViewController(api *Api) *SidecarBrowsersViewController {
	_, source := self.mailDeskOf(api)
	return newSidecarBrowsersViewController(self.ctx, source, defaultSidecarBrowsersSettings())
}

// See sidecarBrowsersSource.
func (self *sidecarMailOwnerSource) listenBrowsers(changed func()) Sub {
	return self.owner.AddEventListener(sidecarBrowserEvents(changed))
}

type sidecarBrowserEvents func()

func (self sidecarBrowserEvents) SidecarEventReceived(event *SidecarEvent) {
	if event != nil && event.Kind == sidecarControlEventKindBrowserWaiting {
		self()
	}
}

// An app that serves the browsers itself. act is a SidecarBrowserAct* value, None for a
// read; the lists after it.
type sidecarBrowsersHolder interface {
	act(ctx context.Context, act string, id string) (*sidecarBrowsersRead, error)
}

// Why no browser reaches this app, whoever holds the logins.
func sidecarBrowsersBlocked() string {
	if runtime.GOOS == "linux" {
		if _, err := os.Stat("/.flatpak-info"); err == nil {
			return SidecarBrowsersBlockedSandbox
		}
	}
	return SidecarBrowsersBlockedNone
}

// See sidecarBrowsersSource.
func (self *sidecarMailOwnerSource) readBrowsers(ctx context.Context) (*sidecarBrowsersRead, error) {
	if blocked := sidecarBrowsersBlocked(); blocked != "" {
		return &sidecarBrowsersRead{blocked: blocked}, nil
	}
	return sidecarMailOwnerRead(self, ctx, func(ctx context.Context, mail *SidecarMail) (*sidecarBrowsersRead, error) {
		vault, person, ok := self.daemonBrowsers(mail)
		if !ok {
			if app := sidecarAppBrowsersOf(self.owner); app != nil {
				return app.act(ctx, SidecarBrowserActNone, "")
			}
			return &sidecarBrowsersRead{blocked: SidecarBrowsersBlockedApp}, nil
		}
		return vault.callBrowsers(ctx, person, sidecarControlMethodMailBrowsers, "")
	})
}

var sidecarBrowserActMethods = map[string]string{
	SidecarBrowserActAllow:  sidecarControlMethodMailBrowsersAllow,
	SidecarBrowserActRefuse: sidecarControlMethodMailBrowsersRefuse,
	SidecarBrowserActRemove: sidecarControlMethodMailBrowsersRemove,
}

// See sidecarBrowsersSource. ctx ends with the app's Sidecar alone: the person may take
// minutes to unlock.
func (self *sidecarMailOwnerSource) actOnBrowser(ctx context.Context, act string, id string) (*sidecarBrowsersRead, error) {
	lists, err := func() (*sidecarBrowsersRead, error) {
		mail, err := self.mail(ctx)
		if err != nil {
			return nil, err
		}
		vault, person, ok := self.daemonBrowsers(mail)
		if app := sidecarAppBrowsersOf(self.owner); !ok && app != nil {
			return app.act(ctx, act, id)
		}
		method := sidecarBrowserActMethods[act]
		if !ok || method == "" {
			return nil, errSidecarMailUnavailable
		}
		return vault.callBrowsers(ctx, person, method, id)
	}()
	if err != nil {
		return nil, sidecarMailRefusalOf(err)
	}
	return lists, nil
}

// The daemon that holds the logins, and who is signed in to this app.
func (self *sidecarMailOwnerSource) daemonBrowsers(mail *SidecarMail) (vault *sidecarMailRemoteBackend, person sidecarViewPerson, ok bool) {
	vault, ok = mail.backend.(*sidecarMailRemoteBackend)
	if signedIn, known := self.sidecarViewMember.(*sidecarViewSignedIn); known {
		person = signedIn.person
	}
	return vault, person, ok
}

// Calls one of the daemon's methods for its browsers. An absent list is no answer.
func (self *sidecarMailRemoteBackend) callBrowsers(ctx context.Context, person sidecarViewPerson, method string, id string) (*sidecarBrowsersRead, error) {
	scope, err := self.mailScope(person)
	if err != nil {
		return nil, err
	}
	params := &sidecarControlMailBrowsersParams{sidecarControlMailScope: *scope, Id: id}
	reply := &sidecarControlMailBrowsersReply{}
	if method == sidecarControlMethodMailBrowsersAllow {
		err = self.askPerson(ctx, method, params, reply)
	} else {
		err = self.remote.call(ctx, method, params, true, reply)
	}
	if err != nil {
		return nil, sidecarMailRemoteErr(err, "read the browsers through its daemon")
	}
	if reply.Refused != "" {
		return nil, self.unlockError(scope, &reply.sidecarControlUnlockRefusal)
	}
	if reply.Browsers == nil || reply.Waiting == nil {
		return nil, errSidecarMailReadEmpty
	}
	return &sidecarBrowsersRead{browsers: sidecarBrowsersOf(*reply.Browsers), waiting: sidecarBrowsersOf(*reply.Waiting)}, nil
}

func sidecarBrowsersOf(browsers []*sidecarControlMailBrowser) []*SidecarBrowser {
	rows := []*SidecarBrowser{}
	for _, browser := range browsers {
		if browser == nil || browser.Id == "" {
			continue
		}
		rows = append(rows, &SidecarBrowser{
			Id: browser.Id, Name: browser.Name, PairedMillis: browser.PairedMs, UsedMillis: browser.UsedMs, Code: browser.Code, UntilMillis: browser.UntilMs,
		})
	}
	return rows
}
