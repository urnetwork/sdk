//go:build sidecar_alone

package alone

// world_search_test.go -- web search outside (server/sidecare2e/alone_world_search_test.go): Brave and Parallel at their own names,
// each paid by itself. What Brave does to a search, and what each of the two got, hangs on a word that no other journey searches for.

import (
	"math/rand/v2"
	"net/url"
	"testing"
)

const (
	brave    = "brave"
	parallel = "parallel"
)

// What a search costs its network, which is a fifth above what the company takes.
var searchPrices = map[string]int64{brave: 6_000_000, parallel: 12_000_000}

// What Brave does to the searches that hold a word.
const (
	braveRefuses   = "refuses"
	braveIsGone    = "gone"
	braveIsPaidTo  = "asks for a stranger"
	searchToolName = "web_search"
)

// The name of a bird that nobody ever saw. It reads as a word does, since what looks like a secret isn't searched for.
func newBird() string {
	const consonants, vowels = "bdfgklmnprstvz", "aeiou"
	name := ""
	for range 6 {
		name += string(consonants[rand.IntN(len(consonants))]) + string(vowels[rand.IntN(len(vowels))])
	}
	return name
}

func (self *World) haveBrave(t *testing.T, does string, bird string) {
	t.Helper()
	self.ask(t, "/search/brave", url.Values{"word": {bird}, "does": {does}})
}

// What a company got of the searches for a bird.
type searchCount struct {
	// requests, those of them with a payment, and the payments that went through
	Asked   int `json:"asked"`
	Carried int `json:"carried"`
	Settled int `json:"settled"`
	// who asked, in their own words
	UserAgents []string `json:"user_agents"`
}

func (self *World) searched(t *testing.T, bird string) (counts map[string]*searchCount) {
	t.Helper()
	self.tell(t, "/search/count", url.Values{"word": {bird}}, &counts)
	return counts
}

// The search went to these companies and to no other. The last one was paid once, and none before it got any money.
func (self *App) requireSearched(bird string, companies ...string) {
	self.t.Helper()
	counts := self.world.searched(self.t, bird)
	for _, company := range []string{brave, parallel} {
		count, isAsked, isPaid := counts[company], false, 0
		for i, each := range companies {
			if each == company {
				isAsked = true
				if i == len(companies)-1 {
					isPaid = 1
				}
			}
		}
		if isAsked != (count.Asked != 0) || count.Carried != isPaid || count.Settled != isPaid {
			self.t.Errorf("%s searched for %s with %v, and %s got %+v", self.Name, bird, companies, company, count)
		}
	}
}
