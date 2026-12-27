//go:build !ios_extension && !js

package sdk

import (
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// The pages that an agent reads are asked for in the first language that the app gave, before the core opened or after, and
// no page gets the others.
func TestSidecarFetchesAskForThePersonsLanguage(t *testing.T) {
	world := newTestSidecarWorld(t)
	api, _ := newMailLocaleApi(t)
	world.space.api = api
	set := func(locales ...string) {
		list := NewStringList()
		list.addAll(locales...)
		api.SetMailLocale("Europe/Zurich", list)
	}
	requireLanguage := func(core *sidecar.Sidecar, expected string) {
		t.Helper()
		client, err := core.FetchClient()
		if err != nil {
			t.Fatal(err)
		}
		if language := client.AcceptLanguage(); language != expected {
			t.Errorf("a page is asked for in %q, not in %q", language, expected)
		}
	}
	set("de_CH", "fr")
	local := world.open(t)
	requireLanguage(local.Core(), "de-CH")
	set("fr", "de-CH")
	requireLanguage(local.Core(), "fr")
	own := sidecar.DefaultSidecarSettings().Fetch.AcceptLanguage
	set("no language at all")
	requireLanguage(local.Core(), own)
	set()
	requireLanguage(local.Core(), own)
	set("it")
	requireLanguage(local.Core(), "it")

	// a closed one hears no more
	world.close(t, local)
	follows := func() bool {
		api.mutex.Lock()
		defer api.mutex.Unlock()
		return 0 < len(api.mailLocaleFollowers)
	}
	for end := time.Now().Add(testSidecarTimeout); follows(); time.Sleep(time.Millisecond) {
		if end.Before(time.Now()) {
			t.Fatal("the languages are still told to a Sidecar that is closed")
		}
	}
}
