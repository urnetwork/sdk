//go:build !ios_extension && !js

package sdk

// sidecar_fetch_language.go -- the language of the pages that an agent reads (DESIGN-COMPUTE §22.4's Accept-Language), for an
// app that runs the core itself: the first of the device's languages, which every app gives at its start and when they change
// (Api.SetMailLocale). The first alone, since a website learns more of a person from the whole list. ur daemon takes its own
// from the system.

import (
	"context"
	"sync"

	"github.com/urnetwork/sidecar"
)

// The first of the space's languages as a fetch may send it, "" for none that reads as one.
func sidecarFetchLanguage(networkSpace *NetworkSpace) string {
	api := networkSpace.GetApi()
	if api == nil {
		return ""
	}
	_, locales := api.getMailLocale()
	if len(locales) == 0 {
		return ""
	}
	language, _ := sidecar.FetchLanguageTag(locales[0])
	return language
}

// Has core's fetches send the space's language, now and as it changes, until ctx ends. With none they send the core's own.
func followSidecarFetchLanguage(ctx context.Context, networkSpace *NetworkSpace, core *sidecar.Sidecar) {
	var stateLock sync.Mutex
	follow := func() {
		// one change after another, each with the language as it is then
		stateLock.Lock()
		defer stateLock.Unlock()
		// a core that has no fetch client, or closes, fetches nothing
		_ = core.SetFetchAcceptLanguage(sidecarFetchLanguage(networkSpace))
	}
	if api := networkSpace.GetApi(); api != nil {
		context.AfterFunc(ctx, api.followMailLocale(follow))
	}
	follow()
}
