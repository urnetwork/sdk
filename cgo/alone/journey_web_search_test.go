//go:build sidecar_alone

package alone

// journey_web_search_test.go -- journey D: the bot searches the web (T12, T49; DESIGN-COMPUTE.md §21; decisions 1484 and 1498). Brave
// answers, and Parallel where Brave can't or where the person chose it. Every search is paid once, to the one that answered, and
// the person sees who that was. (Addresses that an agent opens: journey_search_test.go.)

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// The Compute page's text about web search, read and taken by the person who may.
func (self *App) TakeSearchTerms() {
	self.t.Helper()
	if self.ur != nil {
		// a network that keeps its files itself then has its owner allow it, as the server knows nobody by a device there
		allowing := self.signingIn("compute")
		allowing.optional = true
		shown, err := self.ur.enter(self.t.Context(), []typed{urYes, allowing}, "compute", "terms", "accept", "--device")
		if err != nil {
			self.t.Fatalf("ur compute terms accept: %v: %s", err, shown)
		}
		if !strings.Contains(shown, "web search clause, version 1") {
			self.t.Fatalf("ur takes the person's yes to a text that it doesn't show: %s", shown)
		}
		return
	}
	page := self.Open("Compute")
	defer page.Close()
	terms := page.Await("the terms of web search", func(page Snapshot) bool { return page.Text("terms_version") != "" && page.Bool("terms_may_accept") })
	if strings.TrimSpace(terms.Text("terms_text")) == "" || terms.Bool("search_accepted") {
		self.t.Fatalf("%s doesn't show the terms before its person takes them: %s", self.Name, terms)
	}
	page.Act("AcceptTerms", terms.Text("terms_version"))
	end := page.Await("the person's yes to the terms", func(page Snapshot) bool { return page.Bool("search_current") || page.Text("accept_error_id") != "" })
	if !end.Bool("search_current") {
		self.t.Fatalf("%s doesn't take the person's yes to the terms: %s", self.Name, end)
	}
}

// A Bot whose person has all that a web search needs.
func (self *App) StartSearchingBot() *bot {
	self.t.Helper()
	made := self.StartBot()
	self.TakeSearchTerms()
	return made
}

func searchFor(bird string) []call {
	return []call{{Name: searchToolName, Arguments: map[string]any{"queries": []string{"where does the bird " + bird + " live"}}}}
}

// The agent searches for bird. The answer comes from company, after those of passed didn't take the search, each with why; the
// agent reads both, and the person sees both beside what was found.
func (self *bot) Searches(bird string, company string, passed ...[2]string) {
	self.app.t.Helper()
	heard := self.Hears(searchFor(bird))
	names := map[string]string{brave: "Brave", parallel: "Parallel"}
	if !strings.Contains(heard, "Searched with "+names[company]+".") || strings.Contains(heard, "wasn't used") != (len(passed) != 0) {
		self.app.t.Fatalf("%s's agent searches with %s after %v and hears: %s", self.app.Name, company, passed, heard)
	}
	for _, each := range passed {
		if !strings.Contains(heard, names[each[0]]+" wasn't used") {
			self.app.t.Errorf("%s's agent isn't told that %s wasn't used: %s", self.app.Name, each[0], heard)
		}
	}
	if self.terminal != nil {
		return
	}
	found := Snapshot(nil)
	self.thread.Await("the search for "+bird, func(page Snapshot) bool {
		for _, row := range page.List("rows") {
			if row.Text("tool.name") == searchToolName && slices.ContainsFunc(row.Texts("tool.search.queries"), func(query string) bool { return strings.Contains(query, bird) }) {
				found = row
				return len(row.List("tool.search.results")) != 0
			}
		}
		return false
	})
	over := [][2]string{}
	for _, each := range found.List("tool.search.passed_over") {
		over = append(over, [2]string{each.Text("engine_id"), each.Text("reason_id")})
	}
	if found.Text("tool.search.engine_id") != company || found.Text("tool.search.provider_name") != names[company] || !slices.Equal(over, passed) ||
		int64(found.Number("tool.search.nano_usd")) != searchPrices[company] {
		self.app.t.Errorf("%s shows a search that %s answered after %v as %s", self.app.Name, company, passed, found)
	}
}

// Waits until the network's charges for web search are as is says: who was paid, for how many searches, and how much.
func (self *App) searchCharges(is func(charges []string) bool) {
	self.t.Helper()
	charges := []string{}
	add := func(company string, count float64, nanoUsd float64) {
		charges = append(charges, fmt.Sprintf("%s %v %v", strings.ToLower(company), count, nanoUsd))
	}
	if self.ur != nil {
		self.awaitUrSpend("the charges for the searches as they were", func(shown string) bool {
			charges = []string{}
			view := Snapshot{}
			// behind the sign-in, on the same screen
			_, listed, _ := strings.Cut(shown, "\n{")
			if err := json.NewDecoder(strings.NewReader("{" + listed)).Decode(&view); err != nil {
				self.t.Fatalf("ur compute charges: %v: %s", err, shown)
			}
			for _, row := range view.List("charges") {
				if count := row.Number("charge.units.searches"); count != 0 {
					add(row.Text("names.provider.text"), count, row.Number("charge.amount_nano_usd"))
				}
			}
			return is(charges)
		}, "compute", "charges", "--json")
		return
	}
	page := self.OpenSpend()
	defer page.Close()
	page.Await("the charges for the searches", func(shown Snapshot) bool {
		charges = []string{}
		for _, row := range shown.List("charge_rows") {
			if row.Text("service") == searchToolName {
				add(row.Text("provider_name"), row.Number("search_count"), row.Number("amount_nano_usd"))
			}
		}
		if is(charges) {
			return true
		}
		// a pull on the page
		page.Pull()
		return false
	})
}

// Each of these companies was paid for one search by the network, and nobody else was, in whatever order the payments came in.
func (self *App) requireSearchCharges(companies ...string) {
	self.t.Helper()
	want := []string{}
	for _, company := range companies {
		want = append(want, fmt.Sprintf("%s %v %v", company, float64(1), float64(searchPrices[company])))
	}
	slices.Sort(want)
	self.searchCharges(func(charges []string) bool {
		slices.Sort(charges)
		return slices.Equal(charges, want)
	})
}

// T12: Brave answers a search. It is asked under our own name, and it alone is paid, once.
func TestJourneySearchesTheWeb(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		agent, bird := app.StartSearchingBot(), newBird()
		agent.Searches(bird, brave)
		app.requireSearched(bird, brave)
		if agents := app.world.searched(t, bird)[brave].UserAgents; len(agents) != 1 || !strings.Contains(agents[0], "URnetwork") {
			t.Errorf("%s doesn't say who it is to Brave: %q", app.Name, agents)
		}
		companies := []string{brave}
		if app.ur != nil {
			// the person's own command
			own := newBird()
			if shown := app.Ur("web-search", "where does the bird "+own+" live"); !strings.Contains(shown, "Searched with Brave.") {
				t.Errorf("ur web-search shows: %s", shown)
			}
			app.requireSearched(own, brave)
			companies = append(companies, brave)
		}
		app.requireSearchCharges(companies...)
	})
}

// Brave turns the search away: Parallel answers it, the person sees why, and one payment is made in all. Brave isn't asked again by
// this device, since a no of theirs is one.
func TestJourneySearchesWhereBraveRefuses(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		agent, bird, next := app.StartSearchingBot(), newBird(), newBird()
		app.world.haveBrave(t, braveRefuses, bird)
		agent.Searches(bird, parallel, [2]string{brave, "refused"})
		app.requireSearched(bird, brave, parallel)
		agent.Searches(next, parallel, [2]string{brave, "refused"})
		app.requireSearched(next, parallel)
		app.requireSearchCharges(parallel, parallel)
	})
}

// Brave doesn't answer once: Parallel does, and the next search goes to Brave again.
func TestJourneySearchesWhereBraveIsGone(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		agent, bird, next := app.StartSearchingBot(), newBird(), newBird()
		app.world.haveBrave(t, braveIsGone, bird)
		agent.Searches(bird, parallel, [2]string{brave, "unavailable"})
		app.requireSearched(bird, brave, parallel)
		agent.Searches(next, brave)
		app.requireSearched(next, brave)
		app.requireSearchCharges(brave, parallel)
	})
}

// Whoever asks for Brave's money at an address that isn't Brave's gets none, and is asked no more.
func TestJourneyPaysNoStrangerForASearch(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		agent, bird, next := app.StartSearchingBot(), newBird(), newBird()
		app.world.haveBrave(t, braveIsPaidTo, bird)
		agent.Searches(bird, parallel, [2]string{brave, "payee"})
		app.requireSearched(bird, brave, parallel)
		agent.Searches(next, parallel, [2]string{brave, "payee"})
		app.requireSearched(next, parallel)
		app.requireSearchCharges(parallel, parallel)
	})
}

// Settings > Models > Web search: automatic, Brave or Parallel.
func (self *App) ChooseSearchEngine(engine string) {
	self.t.Helper()
	if self.ur != nil {
		self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "models", "set", "--search-engine="+engine)
		return
	}
	page := self.openToRead("ModelSettings")
	defer page.Close()
	page.Await(engine+" to choose", func(page Snapshot) bool {
		return page.Bool("can_change") && slices.ContainsFunc(page.List("search_engines"), func(row Snapshot) bool { return row.Text("id") == engine && row.Text("state_id") == "" })
	})
	page.Act("SetSearchEngine", engine)
	page.Await(engine+" chosen", func(page Snapshot) bool { return page.Text("search_engine") == engine && page.Text("error_id") == "" })
}

// The setting says engine, as the person finds it when they look again.
func (self *App) requireSearchEngine(engine string) {
	self.t.Helper()
	if self.ur != nil {
		self.Until("on "+engine+" for web search", func() bool { return strings.Contains(self.Ur("models", "settings"), "search_engine: "+engine+" (") })
		return
	}
	page := self.openToRead("ModelSettings")
	defer page.Close()
	page.Await("web search on "+engine, func(page Snapshot) bool { return page.Text("search_engine") == engine })
}

// T49: the person has Parallel alone search, and Brave hears of none of it, also after a restart. Automatic is Brave first again.
// And Brave alone is Brave alone: nobody steps in for it.
func TestJourneyChoosesASearchEngine(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		agent, first, second, third, fourth := app.StartSearchingBot(), newBird(), newBird(), newBird(), newBird()
		app.requireSearchEngine("auto")
		app.ChooseSearchEngine(parallel)
		agent.Searches(first, parallel)
		app.requireSearched(first, parallel)

		agent.Close()
		app.Restart()
		app.AwaitOnline()
		app.requireSearchEngine(parallel)
		agent.Reopen()
		agent.Searches(second, parallel)
		app.requireSearched(second, parallel)

		app.ChooseSearchEngine("auto")
		agent.Searches(third, brave)
		app.requireSearched(third, brave)

		app.ChooseSearchEngine(brave)
		app.world.haveBrave(t, braveIsGone, fourth)
		if heard := agent.Hears(searchFor(fourth)); strings.Contains(heard, "Searched with") {
			t.Errorf("%s has somebody else search where its person chose Brave alone: %s", app.Name, heard)
		}
		if counts := app.world.searched(t, fourth); counts[brave].Asked == 0 || counts[brave].Carried != 0 || counts[parallel].Asked != 0 {
			t.Errorf("%s asked %+v and %+v where its person chose Brave alone", app.Name, counts[brave], counts[parallel])
		}
		app.requireSearchCharges(brave, parallel, parallel)
	})
}

// Nothing is searched before a person has read the terms and taken them (decision 1484). ur asks for them where the person
// searches, and a no there sends nothing.
func TestJourneyTakesTheTermsOfASearch(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		agent, bird, own := app.StartBot(), newBird(), newBird()
		if heard := agent.Hears(searchFor(bird)); !strings.Contains(heard, "terms") || strings.Contains(heard, "Searched with") {
			t.Errorf("%s's agent hears of a search without the terms: %s", app.Name, heard)
		}
		app.requireSearched(bird)
		if app.ur != nil {
			if shown, err := app.ur.enter(t.Context(), []typed{{prompt: "[y/N] ", answer: "n"}}, "web-search", "where does the bird "+own+" live"); err == nil {
				t.Errorf("ur web-search ends well where its person took no terms: %s", shown)
			}
			app.requireSearched(own)
		}
		app.TakeSearchTerms()
		agent.Searches(bird, brave)
		app.requireSearched(bird, brave)
		app.requireSearchCharges(brave)
	})
}

// Settings > Models > Who can read your work: one of its three switches, not_private or light here.
func (self *App) SetTier(tier string, on bool) {
	self.t.Helper()
	word := map[bool]string{true: "on", false: "off"}[on]
	if self.ur != nil {
		self.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "models", "tiers", word, tier)
		return
	}
	page := self.Open("ModelTiers", "en")
	defer page.Close()
	is := func(row Snapshot) bool {
		return row.Text("tier_id") == tier && row.Bool("on") == on && !row.Bool("changing")
	}
	page.Await("the switch of "+tier, func(page Snapshot) bool {
		return slices.ContainsFunc(page.List("tiers"), func(row Snapshot) bool { return row.Text("tier_id") == tier && row.Bool("can_change") })
	})
	page.Act("SetTier", tier, on)
	end := page.Await(tier+" "+word, func(page Snapshot) bool {
		return slices.ContainsFunc(page.List("tiers"), is) || page.Text("error_id") != ""
	})
	if end.Text("error_id") != "" {
		self.t.Fatalf("%s doesn't turn %s %s: %s", self.Name, tier, word, end)
	}
}

// Settings > Models > Web search says of company why it can't be chosen: the privacy tier that is off.
func (self *App) requireSearchTierOff(company string, tier string) {
	self.t.Helper()
	if self.ur != nil {
		self.Until("saying which tier keeps "+company+" out", func() bool { return strings.Contains(self.Ur("models", "settings"), searchTierOff(company, tier)) })
		return
	}
	page := self.openToRead("ModelSettings")
	defer page.Close()
	page.Await(company+" off by its tier", func(page Snapshot) bool {
		return slices.ContainsFunc(page.List("search_engines"), func(row Snapshot) bool {
			return row.Text("id") == company && row.Text("state_id") == "tier_off" && row.Text("tier_id") == tier
		})
	})
}

// What the agent and ur's person hear of a company whose tier is off.
func searchTierOff(company string, tier string) string {
	return map[string]string{brave: "Brave", parallel: "Parallel"}[company] + " is off while " + map[string]string{"light": "Privacy light", "not_private": "Not private"}[tier] + " is off"
}

// The agent's search for bird is answered by nobody, and it hears why: company's tier is off.
func (self *bot) SearchesNothing(bird string, company string, tier string) {
	self.app.t.Helper()
	if heard := self.Hears(searchFor(bird)); strings.Contains(heard, "Searched with") || !strings.Contains(heard, searchTierOff(company, tier)) {
		self.app.t.Errorf("%s's agent searches with %s's %s off and hears: %s", self.app.Name, company, tier, heard)
	}
}

// Each company goes by its own privacy tier (decision 1557). With Not private off a search is Brave's alone: where Brave can't
// answer, nobody does, and Parallel never hears of it. With it on again Parallel takes over as before.
func TestJourneySearchesWithBraveAloneWithNotPrivateOff(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		agent, first, second, own, third := app.StartSearchingBot(), newBird(), newBird(), newBird(), newBird()
		app.SetTier("not_private", false)
		app.requireSearchTierOff(parallel, "not_private")
		agent.Searches(first, brave)
		app.requireSearched(first, brave)

		onlyBrave := func(bird string) {
			if counts := app.world.searched(t, bird); counts[brave].Asked == 0 || counts[brave].Carried != 0 || counts[parallel].Asked != 0 {
				t.Errorf("%s asked %+v and %+v where Brave is gone and Not private is off", app.Name, counts[brave], counts[parallel])
			}
		}
		app.world.haveBrave(t, braveIsGone, second)
		agent.SearchesNothing(second, parallel, "not_private")
		onlyBrave(second)
		if app.ur != nil {
			app.world.haveBrave(t, braveIsGone, own)
			if shown, err := app.ur.enter(t.Context(), nil, "web-search", "where does the bird "+own+" live"); err == nil {
				t.Errorf("ur has somebody else search with Not private off: %s", shown)
			}
			onlyBrave(own)
		}

		app.SetTier("not_private", true)
		app.world.haveBrave(t, braveIsGone, third)
		agent.Searches(third, parallel, [2]string{brave, "unavailable"})
		app.requireSearched(third, brave, parallel)
		app.requireSearchCharges(brave, parallel)
	})
}

// Whoever chose Parallel alone has no search while Not private is off, and Brave isn't asked in its place. ur, whose person searches
// without a model, walks the other ways too: Privacy light off is Parallel alone, and with both off nobody is asked. (The Bot's model
// here is Privacy light itself, so with that off its agent can't work at all.)
func TestJourneySearchesNothingWhereTheChosenCompanysTierIsOff(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		agent, first, second := app.StartSearchingBot(), newBird(), newBird()
		app.ChooseSearchEngine(parallel)
		app.SetTier("not_private", false)
		agent.SearchesNothing(first, parallel, "not_private")
		app.requireSearched(first)
		app.requireSearchEngine(parallel)
		app.SetTier("not_private", true)
		agent.Searches(second, parallel)
		app.requireSearched(second, parallel)
		companies := []string{parallel}
		if app.ur != nil {
			app.ChooseSearchEngine("auto")
			app.SetTier("light", false)
			app.requireSearchTierOff(brave, "light")
			third, fourth := newBird(), newBird()
			if shown := app.Ur("web-search", "where does the bird "+third+" live"); !strings.Contains(shown, "Searched with Parallel.") {
				t.Errorf("ur web-search with Privacy light off shows: %s", shown)
			}
			app.requireSearched(third, parallel)
			companies = append(companies, parallel)
			app.SetTier("not_private", false)
			if shown, err := app.ur.enter(t.Context(), nil, "web-search", "where does the bird "+fourth+" live"); err == nil || !strings.Contains(shown+err.Error(), searchTierOff(brave, "light")) {
				t.Errorf("ur web-search with Enterprise privacy alone ends with %v: %s", err, shown)
			}
			app.requireSearched(fourth)
		}
		app.requireSearchCharges(companies...)
	})
}
