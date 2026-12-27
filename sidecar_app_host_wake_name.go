//go:build !ios_extension && !js

package sdk

// News about the network's name, among what a wake tells of (DESIGN-NAMES.md S8): somebody claims it, a case about it waits
// for an answer or was decided, or it went. The notice says that there is news and nothing else, since others read a lock
// screen too; a tap opens the page Name. The Api names what there is now by ids that change as it does.

import (
	"context"
	"slices"
	"time"
)

// SidecarWakeNotice.KindId of such a notice, on the switch of what is about the account's security.
const sidecarAppNoticeNetworkName = "network_name"

const (
	// how long the Api may take: the rest of a wake doesn't wait for it any longer
	sidecarAppWakeNameTimeout = 5 * time.Second
	// the ids that are read, and kept on file as told
	sidecarAppWakeNameMax = 32
)

type sidecarAppNameSource interface {
	// each thing that there is to know now, empty for nothing. An error is no answer
	sidecarNameNoticeIds(ctx context.Context) ([]string, error)
}

// Reads the ids beside the rest of a wake: the answer waits for them, nil where they can't be read now.
func (self *sidecarAppLocal) readName(ctx context.Context) (answer func() []string) {
	// a build without the page Name has no such source
	if source, ok := any(self.api).(sidecarAppNameSource); ok && self.api != nil {
		return sidecarAppReadName(ctx, source)
	}
	return func() []string { return nil }
}

func sidecarAppReadName(ctx context.Context, source sidecarAppNameSource) (answer func() []string) {
	ids := make(chan []string, 1)
	go func() {
		readCtx, cancel := context.WithTimeout(ctx, sidecarAppWakeNameTimeout)
		defer cancel()
		read, _ := traceWithReturn(func() []string {
			now, err := source.sidecarNameNoticeIds(readCtx)
			if err != nil {
				return nil
			}
			return append([]string{}, now[:min(len(now), sidecarAppWakeNameMax)]...)
		})
		ids <- read
	}()
	return func() []string {
		select {
		case read := <-ids:
			return read
		case <-time.After(sidecarAppWakeNameTimeout):
			return nil
		}
	}
}

// What is new of ids, which are all there is now, and the end of what was told and isn't in them any more.
func (self *sidecarAppToldRecord) namesFound(
	next *sidecarAppToldRecord, notices []*SidecarWakeNotice, endedKeys []string, instance string, ids []string,
) ([]*SidecarWakeNotice, []string) {
	keys := []string{}
	for _, id := range ids {
		keys = append(keys, sidecarAppNoticeKey(sidecarAppNoticeNetworkName, instance, id))
	}
	waits := func(key string) bool { return slices.Contains(keys, key) }
	news := []sidecarAppNews{}
	for _, key := range keys {
		if !slices.Contains(self.Names, key) {
			news = append(news, sidecarAppNews{sidecarAppNoticeMember: sidecarAppNoticeMember{key: key}, link: sidecarShellLinkNetworkName})
		}
	}
	notices, endedKeys = self.tell(notices, endedKeys, instance, sidecarAppNoticeNetworkName, news, waits)
	next.Names = slices.DeleteFunc(slices.Clone(self.Names), func(key string) bool { return !waits(key) })
	for _, key := range self.Names {
		if !waits(key) {
			endedKeys = append(endedKeys, key)
		}
	}
	return notices, append(endedKeys, self.endMany(next, waits, sidecarAppNoticeNetworkName)...)
}

// The most notices of kindId that one wake shows: more are one for all of them. Two about the name would say the same.
func sidecarAppNoticeMax(kindId string) int {
	if kindId == sidecarAppNoticeNetworkName {
		return 1
	}
	return sidecarAppWakeNoticeMax
}
