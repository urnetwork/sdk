//go:build sidecar_alone

package alone

// world_service_test.go -- another company's service, which a person connects (server/sidecare2e/alone_world_service_test.go):
// the page where they sign in, two APIs, and what it heard.

import (
	"net/url"
	"strings"
	"testing"
)

const (
	// its id, which is a new connection's name too, and the one thing that an agent may do there
	serviceId      = "parcels"
	serviceFeature = "orders"
	// what a person reads and accepts before they connect it
	serviceDisclosure = "connect:" + serviceId
	// the API that a call goes to where it names no host, and another one of the same connection
	ordersHost = "orders.parcels.example"
	booksHost  = "books.parcels.example"
	// where both have the orders
	ordersPath = "/v1/orders"
)

// Who the person is at the service.
type serviceAccount struct {
	name string
	// where they sign in, and that name's address, as their browser finds it
	Host    string `json:"host"`
	Address string `json:"address"`
}

// How the service names the account to an app that it let in.
func (self *serviceAccount) email() string { return self.name + "@oauth.example" }

type serviceCalled struct {
	Method string `json:"method"`
	Host   string `json:"host"`
	Path   string `json:"path"`
	Body   string `json:"body"`
	// it came with a sign-in that had ended
	Refused bool `json:"refused"`
}

type serviceHeard struct {
	SignIns int             `json:"sign_ins"`
	Open    int             `json:"open"`
	Ended   int             `json:"ended"`
	Calls   []serviceCalled `json:"calls"`
	// how many requests to a model held a token of this sign-in's
	TokensAtModel int `json:"tokens_at_model"`
}

// What was sent to host to be done there.
func (self *serviceHeard) sent(host string) (bodies []string) {
	for _, call := range self.Calls {
		if call.Host == host && call.Method != "GET" {
			bodies = append(bodies, call.Body)
		}
	}
	return bodies
}

// The person has an account at the service, with one order in it.
func (self *World) serviceAccount(t *testing.T, app *App, item string) *serviceAccount {
	t.Helper()
	name := "dana-" + app.kind + "-" + strings.ToLower(newTalk()[4:12])
	account := askWorld[serviceAccount](t, self, "/service/account", url.Values{"account": {name}, "item": {item}})
	account.name = name
	return &account
}

func (self *World) serviceHeard(t *testing.T, account *serviceAccount) *serviceHeard {
	t.Helper()
	heard := askWorld[serviceHeard](t, self, "/service/heard", url.Values{"account": {account.name}})
	return &heard
}

// From here on the world looks for text in every request to a model.
func (self *World) watchModel(t *testing.T, text string) {
	t.Helper()
	self.ask(t, "/model/watch", url.Values{"text": {text}})
}

// How many requests to a model held text.
func (self *World) modelHeld(t *testing.T, text string) int {
	t.Helper()
	return askWorld[int](t, self, "/model/watched", url.Values{"text": {text}})
}
