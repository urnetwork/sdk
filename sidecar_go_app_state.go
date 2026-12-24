//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_go_app_state.go -- what a Go app does now, worked out of what the core
// says of it, for the list of them and for one's page alike.

import (
	"cmp"
	"slices"
	"strings"
	"unicode"
)

// The run that says what the Go app does: one that runs, else one that is to
// begin, else the one that ended last. Nil for one that never ran.
func (self *sidecarGoApp) lastRun() *sidecarGoAppRun {
	if len(self.runs) == 0 {
		return nil
	}
	rank := func(run *sidecarGoAppRun) int {
		return slices.Index([]string{SidecarGoAppStateWaiting, SidecarGoAppStateRunning}, run.stateId)
	}
	// the first of equals, which is this device's
	return slices.MaxFunc(self.runs, func(a *sidecarGoAppRun, b *sidecarGoAppRun) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(a.sinceMillis(), b.sinceMillis()))
	})
}

func (self *sidecarGoAppRun) running() bool {
	return self.stateId == SidecarGoAppStateRunning
}

// It runs or is to begin, so it can be stopped.
func (self *sidecarGoAppRun) active() bool {
	return self.running() || self.stateId == SidecarGoAppStateWaiting
}

// When it began to be as it is.
func (self *sidecarGoAppRun) sinceMillis() int64 {
	if self.running() {
		return self.startedAtMillis
	}
	return self.endedAtMillis
}

// A SidecarGoAppState* value, and since when, 0 when that is not known.
func (self *sidecarGoApp) state() (stateId string, sinceMillis int64) {
	run := self.lastRun()
	switch {
	case 0 < len(self.questions):
		return SidecarGoAppStateWaiting, 0
	case run != nil:
		return run.stateId, run.sinceMillis()
	case self.file != nil:
		return SidecarGoAppStateNotRun, self.file.builtAtMillis
	}
	return SidecarGoAppStateNotBuilt, 0
}

func (self *sidecarGoApp) isActive() bool {
	return slices.ContainsFunc(self.runs, (*sidecarGoAppRun).active)
}

// The device whose log its page shows: this one when it ran here, else the one it
// ran on last. Nil for one that never ran.
func (self *sidecarGoApp) logRun() *sidecarGoAppRun {
	if i := slices.IndexFunc(self.runs, func(run *sidecarGoAppRun) bool { return run.thisDevice }); 0 <= i {
		return self.runs[i]
	}
	return self.lastRun()
}

// A run asks whether it is still needed.
func (self *sidecarGoApp) isIdle() bool {
	return slices.ContainsFunc(self.runs, func(run *sidecarGoAppRun) bool { return run.running() && run.idle })
}

// The names it publishes now, each once, though two devices publish it.
func (self *sidecarGoApp) names() []*sidecarGoAppName {
	names := []*sidecarGoAppName{}
	for _, run := range self.runs {
		for _, name := range run.names {
			if run.running() && !slices.ContainsFunc(names, func(held *sidecarGoAppName) bool { return held.url == name.url }) {
				names = append(names, name)
			}
		}
	}
	return names
}

// Whether someone outside the network may open a name of this audience, so what
// its Go app sends or spends waits for the person (§58.6). An audience this
// version does not know counts as one.
func sidecarGoAppStrangers(audienceId string) bool {
	return audienceId != SidecarBridgeAudienceMembers && audienceId != SidecarBridgeAudienceDevices
}

// The area a file's import list or the core names, and its own name where this
// version does not know it.
func sidecarGoAppAreaOf(area string) (areaId string, name string) {
	switch area {
	case SidecarGoAppAreaTls, SidecarGoAppAreaEvs, SidecarGoAppAreaMail, SidecarGoAppAreaCalendars, SidecarGoAppAreaSearch,
		SidecarGoAppAreaFetch, SidecarGoAppAreaRecord, SidecarGoAppAreaDns, SidecarGoAppAreaAgents, SidecarGoAppAreaEnclaves,
		SidecarGoAppAreaModels, SidecarGoAppAreaDial:
		return area, ""
	}
	return SidecarGoAppAreaOther, sidecarGoAppLine(area)
}

// Whether what an area does is paid from the person's balance.
func sidecarGoAppSpends(area string) bool {
	return area == SidecarGoAppAreaSearch || area == SidecarGoAppAreaEnclaves || area == SidecarGoAppAreaModels
}

// Untrusted text on one line, as sidecarShownText has it. A name with a line break
// would else put a line of its own into a card that asks for a permission.
func sidecarGoAppLine(text string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		return r
	}, sidecarShownText(text)))
}

// What a search looks for, as every list here compares it.
func sidecarGoAppWords(search string) string {
	return strings.ToLower(strings.TrimSpace(search))
}

func sidecarGoAppFinds(words string, texts ...string) bool {
	return words == "" || slices.ContainsFunc(texts, func(text string) bool { return strings.Contains(strings.ToLower(text), words) })
}
