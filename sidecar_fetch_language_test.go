//go:build !ios_extension && !js

package sdk

import (
	"testing"
)

// An app's core asks for the web pages an agent reads in the person's language, as ur's daemon does in its computer's.
func TestWebPagesAreAskedForInThePersonsLanguage(t *testing.T) {
	app := newTestSidecarWorld(t).open(t)
	core, _ := app.backends()
	fetcher, err := core.FetchClient()
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct{ locale, asked string }{
		{asked: "en"}, {locale: "de-AT", asked: "de-AT"}, {locale: "no language", asked: "de-AT"}, {asked: "en"},
	} {
		app.SetDisclosureLocale(step.locale)
		if asked := fetcher.AcceptLanguage(); asked != step.asked {
			t.Errorf("after %q pages are asked for in %q, not %q", step.locale, asked, step.asked)
		}
	}
}
