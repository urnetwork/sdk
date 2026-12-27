//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/urnetwork/sidecar"
)

// The network's zone at the server. Safe for concurrent use.
type testPublishNameZone struct {
	lock    sync.Mutex
	id      sidecar.Id
	domains []string
	hosts   []sidecar.DnsCustomHost
	// each request with its body
	asked []string
	// what it answers in place of its own, by the path
	statuses map[string]int
	bodies   map[string]string
	errs     map[string]error
}

func newTestPublishNameZone(domains ...string) *testPublishNameZone {
	return &testPublishNameZone{id: sidecar.NewId(), domains: domains, statuses: map[string]int{}, bodies: map[string]string{}, errs: map[string]error{}}
}

func (self *testPublishNameZone) set(change func(zone *testPublishNameZone)) {
	self.lock.Lock()
	defer self.lock.Unlock()
	change(self)
}

func (self *testPublishNameZone) take() []string {
	self.lock.Lock()
	defer self.lock.Unlock()
	asked := self.asked
	self.asked = nil
	return asked
}

func (self *testPublishNameZone) networkId() *sidecar.Id {
	return &self.id
}

func (self *testPublishNameZone) ask(ctx context.Context, path string, request any) (int, []byte, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	asked := path
	if request != nil {
		body, err := json.Marshal(request)
		if err != nil {
			return 0, nil, err
		}
		asked += " " + string(body)
	}
	self.asked = append(self.asked, asked)
	if err := self.errs[path]; err != nil {
		return 0, nil, err
	}
	if status := self.statuses[path]; status != 0 {
		return status, []byte(self.bodies[path]), nil
	}
	var answer any
	switch request := request.(type) {
	case nil:
		zone := &sidecarPublishNameZoneAnswer{NetworkId: self.id, CustomHosts: self.hosts}
		for _, domain := range self.domains {
			zone.CustomDomains = append(zone.CustomDomains, sidecar.DnsCustomDomain{Domain: domain})
		}
		answer = zone
	case *sidecar.DnsCustomHostAddRequest:
		host := sidecar.DnsCustomHost{Host: request.Host, Owner: request.Owner, CaaMode: request.Mode}
		self.hosts = append(self.hosts, host)
		answer = &sidecar.DnsCustomHostAnswer{CustomHost: &host}
	case *sidecar.DnsCustomHostRemoveRequest:
		self.hosts = slices.DeleteFunc(slices.Clone(self.hosts), func(host sidecar.DnsCustomHost) bool { return host.Host == request.Host })
		answer = &sidecar.DnsCustomHostAnswer{Removed: true}
	}
	body, err := json.Marshal(answer)
	return http.StatusOK, body, err
}

const testPublishNameTerms = "https://ca.example/documents/LE-SA-v1.6-August-18-2026.pdf"

// Changes the own address of the first name there.
func (self *testPublishNameComputer) becomeOwn(state string, change func(own *sidecar.TlsNameOwn)) {
	self.set(func(computer *testPublishNameComputer) {
		name := *computer.names[0]
		own := *name.Own
		name.State, name.ApprovalId, name.Own = sidecar.TlsNameOpen, nil, &own
		own.State = state
		if change != nil {
			change(&own)
		}
		computer.names = append([]*sidecar.TlsName{&name}, computer.names[1:]...)
	})
}

// From one of the network's domains to the page at the person's own address: the host is added by their press alone, once
// the computer says that it can be, and it is taken out as the name leaves the list.
func TestSidecarPublishNameOnAnOwnDomain(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		computer, zone := newTestPublishNameComputer(), newTestPublishNameZone("example.com", "example.org")
		computer.terms = testPublishNameTerms
		view := openTestPublishNameViewBeside(t, ownerCtx, computer, zone)
		if asked := zone.take(); len(asked) != 0 {
			t.Fatalf("the list alone asked %q", asked)
		}
		view.OpenForm(5173)
		form := view.form()
		if !slices.Equal(form.Domains.getAll(), []string{"example.com", "example.org"}) || form.DomainsReasonId != "" || form.Domain != "" || form.RecordWayIds.Len() != 0 ||
			form.AlsoHost != "" || form.TermsUrl != "" || form.Host != "vite.acme.ur.network" || !form.CanPublish {
			t.Fatalf("%+v", form)
		}
		view.SetDomain("example.net")
		if form := view.form(); form.Domain != "" {
			t.Fatalf("takes a domain that isn't offered: %+v", form)
		}
		view.SetDomain("example.com")
		form = view.form()
		if form.Domain != "example.com" || form.Name != "vite" || form.Host != "vite.example.com" || form.AlsoHost != "vite-example-com.acme.ur.network" ||
			!slices.Equal(form.RecordWayIds.getAll(), []string{SidecarPublishNameWayAddress, SidecarPublishNameWayAlias}) || form.RecordWayId != SidecarPublishNameWayAddress ||
			form.TermsUrl != testPublishNameTerms || form.TermsVersion != "LE-SA-v1.6-August-18-2026" || !form.CanPublish {
			t.Fatalf("%+v", form)
		}
		view.SetName(" WWW ")
		view.SetRecordWay(SidecarPublishNameWayAlias)
		seen := view.form()
		view.SetRecordWay(SidecarPublishNameWayAddress)
		form = view.form()
		if form.Host != "www.example.com" || seen.RecordWayId != SidecarPublishNameWayAlias || seen.Digest == form.Digest {
			t.Fatalf("%+v, %+v", seen, form)
		}
		computer.take()
		view.Publish(seen.Digest)
		sidecarViewSettle()
		view.checkMade()
		view.Publish(form.Digest)
		name := view.name()
		view.checkMade(fmt.Sprintf(`tls.name_publish {"port":5173,"service":"vite","name":"www-example-com","audience":"members","expires_ms":%d,`+
			`"own_host":"www.example.com","own_domain":"example.com","own_mode":"strong","terms":%q}`, form.DurationMillis, testPublishNameTerms))
		if !name.Own || name.StateId != SidecarPublishNameStateAsking || name.OwnStateId != "" || name.Host != "www.example.com" || name.AlsoHost != "www-example-com.acme.ur.network" ||
			name.RecordWayId != SidecarPublishNameWayAddress || name.CanAllow || name.CanCheck || name.Url != "" {
			t.Fatalf("%+v", name)
		}

		// its account's record first: nothing can be added before that is seen
		computer.becomeOwn(sidecar.TlsNameOwnRecords, func(own *sidecar.TlsNameOwn) {
			own.Records = []*sidecar.TlsNameRecord{
				{Use: SidecarPublishNameRecordCaa, Type: "CAA", Name: "www.example.com", Value: `0 issue "letsencrypt.org; accounturi=https://ca.example/acct/1"`},
				{Use: "of a newer ur", Type: "TXT", Name: "x.example.com", Value: "y"},
			}
			own.CheckedMs = 1_800_000_000_000
		})
		name = view.name()
		if name.StateId != SidecarPublishNameStateOpening || name.OwnStateId != SidecarPublishNameOwnRecords || name.Records.Len() != 1 || name.Records.Get(0).Found ||
			name.CheckedMillis != 1_800_000_000_000 || name.CanAllow || !name.CanCheck || name.CanNewLink || name.Url != "" {
			t.Fatalf("%+v", name)
		}
		zone.take()
		view.AllowHost(name.Key)
		sidecarViewSettle()
		if asked := zone.take(); len(asked) != 0 {
			t.Fatalf("added before it can be: %q", asked)
		}
		computer.becomeOwn(sidecar.TlsNameOwnUnallowed, func(own *sidecar.TlsNameOwn) { own.Records[0].Found = true })
		if name = view.name(); !name.CanAllow || name.OwnStateId != SidecarPublishNameOwnUnallowed || len(zone.take()) != 0 {
			t.Fatalf("%+v", name)
		}
		computer.take()
		view.AllowHost(name.Key)
		view.AllowHost(name.Key)
		if name = view.name(); name.Working || name.ErrorId != "" {
			t.Fatalf("%+v", name)
		}
		if asked := zone.take(); !slices.Equal(asked, []string{sidecar.NetworkDnsCustomHostAddPath + ` {"host":"www.example.com","owner":"www-example-com.acme.ur.network.","mode":"strong"}`}) {
			t.Fatalf("%q", asked)
		}
		view.checkMade(`tls.name_check {"key":"name-0"}`)

		computer.becomeOwn(sidecar.TlsNameOwnOpen, func(own *sidecar.TlsNameOwn) { own.Url = "https://www.example.com" })
		if name = view.name(); name.StateId != SidecarPublishNameStateOpen || name.Url != "https://www.example.com" || name.CanAllow || name.CanCheck {
			t.Fatalf("%+v", name)
		}

		// a stop leaves the host, where it opens nothing
		view.StopName(name.Key)
		if name = view.name(); name.StateId != SidecarPublishNameStateEnded || !name.Own || name.OwnStateId != "" || name.Records.Len() != 0 || name.CanAllow || name.CanCheck || name.Url != "" {
			t.Fatalf("%+v", name)
		}
		if asked := zone.take(); len(asked) != 0 {
			t.Fatalf("%q", asked)
		}
		view.OpenAgain(name.Key)
		if form := view.form(); form.Domain != "example.com" || form.Name != "www" || form.Host != "www.example.com" || form.RecordWayId != SidecarPublishNameWayAddress || !form.CanPublish {
			t.Fatalf("%+v", form)
		}
		view.CloseForm()
		zone.take()
		computer.take()
		view.ForgetName(name.Key)
		sidecarViewSettle()
		if asked := zone.take(); !slices.Equal(asked, []string{sidecar.NetworkDnsPath, sidecar.NetworkDnsCustomHostRemovePath + ` {"host":"www.example.com"}`}) {
			t.Fatalf("%q", asked)
		}
		view.checkMade(`tls.name_forget {"key":"name-0"}`)
		if names := view.GetSnapshot().Names; names.Len() != 0 {
			t.Fatalf("%d names", names.Len())
		}
	})
}

// The domain itself takes no CNAME. By a CNAME the host is added with what the page said about it accepted, which no other
// press says.
func TestSidecarPublishNameOwnDomainItselfAndByAName(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		computer, zone := newTestPublishNameComputer(), newTestPublishNameZone("example.com")
		view := openTestPublishNameViewBeside(t, ownerCtx, computer, zone)
		view.OpenForm(8080)
		view.form()
		view.SetDomain("example.com")
		view.SetRecordWay(SidecarPublishNameWayAlias)
		view.SetName("")
		form := view.form()
		if form.Host != "example.com" || form.Name != "" || !slices.Equal(form.RecordWayIds.getAll(), []string{SidecarPublishNameWayAddress}) || form.RecordWayId != SidecarPublishNameWayAddress || !form.CanPublish {
			t.Fatalf("%+v", form)
		}
		view.SetName("shop")
		if form = view.form(); form.RecordWayId != SidecarPublishNameWayAlias || form.Host != "shop.example.com" {
			t.Fatalf("%+v", form)
		}
		view.Publish(form.Digest)
		view.name()
		computer.becomeOwn(sidecar.TlsNameOwnUnallowed, nil)
		name := view.name()
		if name.RecordWayId != SidecarPublishNameWayAlias || !name.CanAllow {
			t.Fatalf("%+v", name)
		}
		zone.take()
		view.AllowHost(name.Key)
		view.name()
		if asked := zone.take(); !slices.Equal(asked, []string{sidecar.NetworkDnsCustomHostAddPath + ` {"host":"shop.example.com","owner":"shop-example-com.acme.ur.network.","mode":"weak","weak_disclosure_accepted":true}`}) {
			t.Fatalf("%q", asked)
		}
	})
}

// Why a host couldn't be added is said by an id, with its day where there is one, and the next press may go through.
func TestSidecarPublishNameSaysWhyAHostWasRefused(t *testing.T) {
	limited := func(limitKey string, untilMillis int64) string {
		body, err := json.Marshal(&sidecar.QuotaRefusal{LimitKey: limitKey, Limit: 1, Used: 1, UntilMs: untilMillis})
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	for _, c := range []struct {
		status      int
		body        string
		id          string
		untilMillis int64
	}{
		{status: http.StatusUnauthorized, id: SidecarPublishNameErrorSignIn},
		{status: http.StatusForbidden, body: `{"code":"sign_in_again"}`, id: SidecarPublishNameErrorSignIn},
		{status: http.StatusForbidden, body: RolePermissionRefusedMessage, id: SidecarPublishNameErrorRole},
		{status: http.StatusForbidden, body: `{"code":"refused"}`, id: SidecarPublishNameErrorRefused},
		{status: http.StatusBadRequest, id: SidecarPublishNameErrorRefused},
		{status: http.StatusConflict, id: SidecarPublishNameErrorMapped},
		{status: http.StatusPaymentRequired, body: limited("dns_entries", 0), id: SidecarPublishNameErrorEntries},
		{status: http.StatusPaymentRequired, body: limited(sidecar.AclTlsEndpointsLimitKey, 1_800_000_000_000), id: SidecarPublishNameErrorFirstDays, untilMillis: 1_800_000_000_000},
		{status: http.StatusPaymentRequired, body: limited(sidecar.AclTlsEndpointsLimitKey, 0), id: SidecarPublishNameErrorRestricted},
		{status: http.StatusTooManyRequests, id: SidecarPublishNameErrorNotReached},
		{status: http.StatusServiceUnavailable, id: SidecarPublishNameErrorNotReached},
	} {
		if refusal := sidecarPublishNameZoneRefusal(c.status, []byte(c.body)); refusal.id != c.id || refusal.untilMillis != c.untilMillis {
			t.Errorf("%d %s: %+v, want %s until %d", c.status, c.body, refusal, c.id, c.untilMillis)
		}
	}
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		computer, zone := newTestPublishNameComputer(), newTestPublishNameZone("example.com")
		view := openTestPublishNameViewBeside(t, ownerCtx, computer, zone)
		view.OpenForm(8080)
		view.form()
		view.SetDomain("example.com")
		view.Publish(view.form().Digest)
		view.name()
		computer.becomeOwn(sidecar.TlsNameOwnUnallowed, nil)
		key := view.name().Key
		zone.set(func(zone *testPublishNameZone) {
			zone.statuses[sidecar.NetworkDnsCustomHostAddPath] = http.StatusPaymentRequired
			zone.bodies[sidecar.NetworkDnsCustomHostAddPath] = limited(sidecar.AclTlsEndpointsLimitKey, 1_800_000_000_000)
		})
		view.AllowHost(key)
		if name := view.name(); name.ErrorId != SidecarPublishNameErrorFirstDays || name.UntilErrorMillis != 1_800_000_000_000 || !name.CanAllow {
			t.Fatalf("%+v", name)
		}
		zone.set(func(zone *testPublishNameZone) { delete(zone.statuses, sidecar.NetworkDnsCustomHostAddPath) })
		view.AllowHost(key)
		if name := view.name(); name.ErrorId != "" || name.UntilErrorMillis != 0 {
			t.Fatalf("%+v", name)
		}
	})
}

// A name whose host can't be taken out stays in the list with the reason. A host that leads elsewhere by now stays.
func TestSidecarPublishNameForgetTakesOnlyItsOwnHostOut(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, c := range []struct {
			name           string
			owner          string
			leadsElsewhere bool
			err            error
			asked          int
			stays          bool
		}{
			{name: "its own", owner: "nginx-example-com.acme.ur.network.", asked: 2},
			{name: "of another name", owner: "other.acme.ur.network.", asked: 1},
			{name: "not in the zone", asked: 1},
			{name: "a page of another device", owner: "nginx-example-com.acme.ur.network.", leadsElsewhere: true},
			{name: "the zone can't be read", owner: "nginx-example-com.acme.ur.network.", err: errors.New("offline"), asked: 1, stays: true},
		} {
			computer, zone := newTestPublishNameComputer(), newTestPublishNameZone("example.com")
			view := openTestPublishNameViewBeside(t, ownerCtx, computer, zone)
			view.OpenForm(8080)
			view.form()
			view.SetDomain("example.com")
			view.Publish(view.form().Digest)
			key := view.name().Key
			view.StopName(key)
			view.name()
			computer.set(func(computer *testPublishNameComputer) { computer.names[0].Own.LeadsElsewhere = c.leadsElsewhere })
			view.Refresh()
			view.name()
			zone.set(func(zone *testPublishNameZone) {
				if c.owner != "" {
					zone.hosts = []sidecar.DnsCustomHost{{Host: "nginx.example.com", Owner: c.owner}}
				}
				zone.errs[sidecar.NetworkDnsPath] = c.err
			})
			zone.take()
			view.ForgetName(key)
			sidecarViewSettle()
			asked, names := zone.take(), view.GetSnapshot().Names
			if len(asked) != c.asked || (names.Len() != 0) != c.stays {
				t.Fatalf("%s: asked %q, %d names", c.name, asked, names.Len())
			}
			if c.stays && names.Get(0).ErrorId != SidecarPublishNameErrorNotReached {
				t.Fatalf("%s: %+v", c.name, names.Get(0))
			}
			view.Close()
		}
	})
}

// Without a domain to choose the sheet says why, and gives names of ours as ever.
func TestSidecarPublishNameWithoutAnOwnDomain(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		computer := newTestPublishNameComputer()
		for reasonId, change := range map[string]func(zone *testPublishNameZone){
			SidecarPublishNameDomainsNone: func(zone *testPublishNameZone) {},
			SidecarPublishNameDomainsRole: func(zone *testPublishNameZone) {
				zone.statuses[sidecar.NetworkDnsPath], zone.bodies[sidecar.NetworkDnsPath] = http.StatusForbidden, RolePermissionRefusedMessage
			},
			SidecarPublishNameDomainsSignIn: func(zone *testPublishNameZone) { zone.statuses[sidecar.NetworkDnsPath] = http.StatusUnauthorized },
			SidecarPublishNameDomainsUnread: func(zone *testPublishNameZone) { zone.errs[sidecar.NetworkDnsPath] = errors.New("offline") },
		} {
			zone := newTestPublishNameZone()
			change(zone)
			view := openTestPublishNameViewBeside(t, ownerCtx, computer, zone)
			view.OpenForm(5173)
			if form := view.form(); form.Domains.Len() != 0 || form.DomainsReasonId != reasonId || !form.CanPublish {
				t.Fatalf("%s: %+v", reasonId, form)
			}
			view.Close()
		}

		// another network's sign-in names no domain of this computer's
		zone := &testPublishNameOtherZone{newTestPublishNameZone("example.com")}
		view := openTestPublishNameViewBeside(t, ownerCtx, computer, zone)
		view.OpenForm(5173)
		if form := view.form(); form.Domains.Len() != 0 || form.DomainsReasonId != SidecarPublishNameDomainsUnread {
			t.Fatalf("%+v", form)
		}
		view.Close()

		// where the person's sign-in isn't at hand nothing is offered or said
		view = openTestPublishNameView(t, ownerCtx, computer)
		view.OpenForm(5173)
		if form := view.form(); form.Domains.Len() != 0 || form.DomainsReasonId != "" || !form.CanPublish {
			t.Fatalf("%+v", form)
		}
	})
}

type testPublishNameOtherZone struct {
	*testPublishNameZone
}

func (self *testPublishNameOtherZone) networkId() *sidecar.Id {
	id := sidecar.NewId()
	return &id
}

// A computer that gives no own address, or not this one, says so, and terms that nobody can open aren't agreed to.
func TestSidecarPublishNameOwnAddressThatCannotBeGiven(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		computer, zone := newTestPublishNameComputer(), newTestPublishNameZone("example.com")
		view := openTestPublishNameViewBeside(t, ownerCtx, computer, zone)
		view.OpenForm(8080)
		view.form()
		computer.set(func(computer *testPublishNameComputer) { computer.old = true })
		view.SetDomain("example.com")
		if form := view.form(); form.StepId != SidecarPublishNameStepFailed || form.ErrorId != SidecarPublishNameErrorOwnNone || form.CanPublish || form.Digest != "" {
			t.Fatalf("%+v", form)
		}
		view.SetDomain("")
		if form := view.form(); form.StepId != "" || form.Domain != "" || form.Name != "nginx" || !form.CanPublish {
			t.Fatalf("%+v", form)
		}
		computer.set(func(computer *testPublishNameComputer) { computer.old = false })
		view.SetDomain("example.com")
		view.form()
		for problem, id := range map[string]string{sidecar.TlsNameProblemOwnHost: SidecarPublishNameErrorInvalid, sidecar.TlsNameProblemOwnTaken: SidecarPublishNameErrorOwnTaken} {
			computer.set(func(computer *testPublishNameComputer) { computer.problems[sidecar.TlsMethodNameChoices] = problem })
			view.SetName("a-" + strings.ReplaceAll(problem, "_", "-"))
			if form := view.form(); form.NameErrorId != id || form.CanPublish {
				t.Fatalf("%s: %+v", problem, form)
			}
		}
		computer.set(func(computer *testPublishNameComputer) { delete(computer.problems, sidecar.TlsMethodNameChoices) })
		for _, terms := range []string{"http://ca.example/terms", "https://person@ca.example/terms", "javascript:alert(1)", "https://ca.example/te\u202erms"} {
			computer.set(func(computer *testPublishNameComputer) { computer.terms = terms })
			view.SetName(fmt.Sprintf("shop-%d", len(terms)))
			if form := view.form(); form.TermsUrl != "" || form.CanPublish {
				t.Fatalf("%q: %+v", terms, form)
			}
		}
		// the network has the domain no more
		computer.set(func(computer *testPublishNameComputer) { computer.terms = "" })
		zone.set(func(zone *testPublishNameZone) { zone.domains = nil })
		view.Refresh()
		if form := view.form(); form.Domain != "" || form.DomainsReasonId != SidecarPublishNameDomainsNone || form.Host != "nginx.acme.ur.network" {
			t.Fatalf("%+v", form)
		}
	})
}
