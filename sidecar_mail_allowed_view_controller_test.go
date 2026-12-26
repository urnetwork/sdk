//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_allowed_view_controller_test.go -- the domains a person lets mail go
// to although their mail server can't be authenticated: that one is allowed only for
// the days the app offers, that the same press after the approval is of the same
// end, and that what stands is read and never guessed.

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"
)

// A device's choices.
type testMailAllowed struct {
	lock    sync.Mutex
	left    bool
	ends    map[string]int64
	readErr error
	// what the next write comes to
	writeErr error
	writes   []string
}

func (self *testMailAllowed) do(change func()) {
	self.lock.Lock()
	defer self.lock.Unlock()
	change()
}

func (self *testMailAllowed) current() bool {
	self.lock.Lock()
	defer self.lock.Unlock()
	return !self.left
}

func (self *testMailAllowed) readAllowedDomains(ctx context.Context) ([]*sidecarDeskAllowedDomain, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	if self.readErr != nil {
		return nil, self.readErr
	}
	domains := []*sidecarDeskAllowedDomain{}
	for domain, end := range self.ends {
		domains = append(domains, &sidecarDeskAllowedDomain{domain: domain, endMillis: end})
	}
	return domains, nil
}

func (self *testMailAllowed) allowDomain(ctx context.Context, domain string, end time.Time) error {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.writes = append(self.writes, fmt.Sprintf("allow %s until %s", domain, end.UTC().Format(time.RFC3339)))
	if self.writeErr == nil {
		self.ends[domain] = end.UnixMilli()
	}
	return self.writeErr
}

func (self *testMailAllowed) endAllowedDomain(ctx context.Context, domain string) error {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.writes = append(self.writes, "end "+domain)
	if self.writeErr == nil {
		delete(self.ends, domain)
	}
	return self.writeErr
}

func (self *testMailAllowed) checkWrites(t *testing.T, want ...string) {
	t.Helper()
	self.lock.Lock()
	defer self.lock.Unlock()
	if !slices.Equal(self.writes, want) {
		t.Errorf("it wrote %q, want %q", self.writes, want)
	}
	self.writes = nil
}

func openTestMailAllowed(ctx context.Context, source *testMailAllowed) *SidecarMailAllowedViewController {
	allowed := newSidecarMailAllowedViewController(ctx, source, defaultSidecarMailAllowedSettings())
	allowed.Start()
	sidecarViewSettle()
	return allowed
}

func testMailAllowedDomains(snapshot *SidecarMailAllowedSnapshot) []string {
	domains := []string{}
	for _, domain := range snapshot.Domains.getAll() {
		domains = append(domains, domain.Domain)
	}
	return domains
}

// From the message that wasn't sent to the choice, over the approval, and to its end: the end it is approved for is the
// one that the second press names, also from a screen that was opened anew.
func TestMailAllowsOneDomainForSomeDays(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := &testMailAllowed{ends: map[string]int64{"z.example": 0, "b.example": time.Now().Add(time.Hour).UnixMilli()}}
		allowed := openTestMailAllowed(ctx, source)
		allowed.ShowDomain("Plain.Example.")
		sidecarViewSettle()
		now := allowed.GetSnapshot()
		if now.Read.State != SidecarReadContent || !slices.Equal(testMailAllowedDomains(now), []string{"b.example", "z.example"}) ||
			now.Shown == nil || now.Shown.Domain != "plain.example" || now.Shown.Allowed || !now.Shown.CanAllow || now.Shown.CanEnd {
			t.Fatalf("at first it is %s", sidecarTestJson(t, now))
		}

		// no choice without an end, nor of other days than those offered
		for _, days := range []int{0, -1, 2, 365} {
			if allowed.Allow("plain.example", days); allowed.EndMillis(days) != 0 {
				t.Errorf("%d days are offered", days)
			}
		}
		allowed.Allow("", SidecarMailAllowWeek)
		allowed.End("plain.example")
		sidecarViewSettle()
		source.checkWrites(t)

		end := time.UnixMilli(allowed.EndMillis(SidecarMailAllowWeek)).UTC()
		if left := time.Until(end); left < 7*24*time.Hour || 8*24*time.Hour < left || !end.Equal(end.Truncate(24*time.Hour)) {
			t.Fatalf("7 days end at %s", end)
		}
		write := "allow plain.example until " + end.Format(time.RFC3339)
		source.do(func() { source.writeErr = &sidecarMailRefusal{approvalId: "a1"} })
		allowed.Allow("plain.example", SidecarMailAllowWeek)
		allowed.Allow("plain.example", SidecarMailAllowWeek)
		sidecarViewSettle()
		source.checkWrites(t, write)
		if now = allowed.GetSnapshot(); now.Shown.Allowed || now.Shown.Act != SidecarMailAllowedActAllow || now.Shown.Task.State != SidecarMailTaskWaiting ||
			now.Shown.Task.ApprovalId != "a1" || !now.Shown.CanAllow {
			t.Fatalf("while it waits it is %s", sidecarTestJson(t, now))
		}
		allowed.Close()

		allowed = openTestMailAllowed(ctx, source)
		allowed.ShowDomain("plain.example")
		source.do(func() { source.writeErr = nil })
		allowed.Allow("PLAIN.example", SidecarMailAllowWeek)
		sidecarViewSettle()
		source.checkWrites(t, write)
		if now = allowed.GetSnapshot(); !now.Shown.Allowed || now.Shown.EndMillis != end.UnixMilli() || !now.Shown.CanEnd || now.Shown.Task.State != SidecarMailTaskDone ||
			!slices.Equal(testMailAllowedDomains(now), []string{"b.example", "plain.example", "z.example"}) {
			t.Fatalf("allowed it is %s", sidecarTestJson(t, now))
		}

		// ended elsewhere, or by its time, it leaves by itself
		source.do(func() { delete(source.ends, "b.example") })
		sidecarViewSettle()
		sidecarViewSettle()
		if domains := testMailAllowedDomains(allowed.GetSnapshot()); !slices.Equal(domains, []string{"plain.example", "z.example"}) {
			t.Errorf("a minute later there are %q", domains)
		}
		allowed.End("plain.example")
		sidecarViewSettle()
		source.checkWrites(t, "end plain.example")
		if now = allowed.GetSnapshot(); now.Shown.Allowed || now.Shown.CanEnd || now.Shown.Act != SidecarMailAllowedActEnd || now.Shown.Task.State != SidecarMailTaskDone {
			t.Errorf("ended it is %s", sidecarTestJson(t, now))
		}
	})
}

// A choice that was refused, or whose answer never came, shows what stands; a member who left is shown nobody's domains.
func TestMailAllowedDomainsSayWhatStands(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := &testMailAllowed{ends: map[string]int64{}}
		allowed := openTestMailAllowed(ctx, source)
		allowed.ShowDomain("plain.example")
		sidecarViewSettle()
		if now := allowed.GetSnapshot(); now.Read.State != SidecarReadEmpty {
			t.Fatalf("with none it is %+v", now.Read)
		}
		for _, each := range []struct {
			err     error
			state   string
			errorId string
		}{
			{&sidecarMailRefusal{code: SidecarMailErrorAllowedFull}, SidecarMailTaskRefused, SidecarMailErrorAllowedFull},
			{&sidecarMailRefusal{code: "MAIL_UNAVAILABLE", unknown: true}, SidecarMailTaskUnknown, "MAIL_UNAVAILABLE"},
		} {
			source.do(func() { source.writeErr = each.err })
			allowed.Allow("plain.example", SidecarMailAllowDay)
			sidecarViewSettle()
			if now := allowed.GetSnapshot().Shown; now.Allowed || now.Task.State != each.state || now.Task.ErrorId != each.errorId {
				t.Errorf("%v: it is %+v, %+v", each.err, now, now.Task)
			}
		}
		source.do(func() { source.left = true })
		allowed.Refresh()
		sidecarViewSettle()
		if now := allowed.GetSnapshot(); now.Read.State != SidecarReadNotAllowed || now.Domains.Len() != 0 || now.Shown != nil {
			t.Errorf("after the member left it is %s", sidecarTestJson(t, now))
		}
	})
}
