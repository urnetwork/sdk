//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_assistants_cloud_source.go -- the switch of the person's cloud computers
// (sidecar_assistants_cloud.go), each asked at that computer, over the link that manages the agents there. The link is the one
// that the names of its ports take (sidecar_publish_name_enclave.go), and the computer checks who asks, each time.

import (
	"context"
	"sync"
	"time"

	"github.com/urnetwork/sidecar"
)

// How long the page waits for one cloud computer, while the others and the rest of the page are read.
const sidecarAssistantsCloudTimeout = 8 * time.Second

// Safe for concurrent use.
type sidecarAssistantsClouds struct {
	callerOf func() (*sidecarHarnessCaller, error)

	stateLock sync.Mutex
	// by the enclave's id, those that ran when they were read last
	links map[string]*sidecarPublishNameEnclave
	// how many pages follow them: the links end with the last
	followCount int
}

func newSidecarAssistantsClouds(callerOf func() (*sidecarHarnessCaller, error)) *sidecarAssistantsClouds {
	return &sidecarAssistantsClouds{callerOf: callerOf, links: map[string]*sidecarPublishNameEnclave{}}
}

func (self *sidecarAssistantsClouds) followBy(count int) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.followCount += count
	for _, link := range self.links {
		// ending a link asks its computer
		go link.followBy(count)
	}
}

func (self *sidecarAssistantsClouds) follow() Sub {
	self.followBy(1)
	return newSub(sync.OnceFunc(func() { self.followBy(-1) }))
}

// The links to the computers of enclaveIds, and none to another any more.
func (self *sidecarAssistantsClouds) linksTo(enclaveIds []string) map[string]*sidecarPublishNameEnclave {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	links := map[string]*sidecarPublishNameEnclave{}
	for _, enclaveId := range enclaveIds {
		link := self.links[enclaveId]
		if link == nil {
			link = newSidecarPublishNameEnclave(enclaveId, self.callerOf)
			link.followBy(self.followCount)
		}
		links[enclaveId] = link
	}
	for enclaveId, link := range self.links {
		if links[enclaveId] == nil {
			go link.followBy(-self.followCount)
		}
	}
	self.links = links
	return links
}

// Reads them while the rest of the page is read: the answer waits for them.
func (self *sidecarAssistantsClouds) start(ctx context.Context) func() (clouds []*SidecarAssistantsCloud, unread bool) {
	done := make(chan struct{})
	var clouds []*SidecarAssistantsCloud
	var err error
	go func() {
		defer close(done)
		clouds, err = self.read(ctx)
	}()
	return func() ([]*SidecarAssistantsCloud, bool) {
		<-done
		return clouds, err != nil
	}
}

// The ones that run now, in the list's order, which is by name.
func (self *sidecarAssistantsClouds) read(ctx context.Context) ([]*SidecarAssistantsCloud, error) {
	caller, err := self.callerOf()
	if err != nil {
		return nil, err
	}
	enclaves, err := caller.enclaves(ctx)
	if err != nil {
		return nil, err
	}
	clouds := []*SidecarAssistantsCloud{}
	enclaveIds := []string{}
	unreachable := map[string]bool{}
	for _, enclave := range enclaves {
		if enclave == nil || enclave.State != "running" || enclave.Role != "agents" || enclave.Name == "" {
			continue
		}
		key := enclave.EnclaveId.String()
		clouds = append(clouds, &SidecarAssistantsCloud{Key: key, DeviceId: sidecarStandingIdText(enclave.SidecarId), Name: sidecarViewLine(enclave.Name),
			Status:      &SidecarAssistantsHere{StateId: SidecarAssistantsCantServe, RefusalId: SidecarAssistantsRefusedUnreachable},
			isCathedral: enclave.Provider == sidecar.EnclaveProviderCathedral})
		enclaveIds = append(enclaveIds, key)
		unreachable[key] = enclave.Unreachable || enclave.SidecarId == nil
	}
	links := self.linksTo(enclaveIds)
	var wait sync.WaitGroup
	for _, cloud := range clouds {
		if unreachable[cloud.Key] {
			continue
		}
		wait.Add(1)
		go func() {
			defer wait.Done()
			askCtx, cancel := context.WithTimeout(ctx, sidecarAssistantsCloudTimeout)
			defer cancel()
			reply := &sidecar.DaemonAssistantsReply{}
			if err := links[cloud.Key].ask(askCtx, sidecar.DaemonMethodAssistantsStatus, sidecarAssistantsCloudParams, reply); err != nil {
				return
			}
			if reply.View != nil && reply.View.Here != nil {
				cloud.Status = sidecarAssistantsHereOf(reply.View.Here)
			}
		}()
	}
	wait.Wait()
	return clouds, ctx.Err()
}

func sidecarAssistantsCloudParams(network string) any {
	return &sidecar.DaemonAssistantsParams{Network: network}
}

// See sidecarAssistantsSource. An act whose answer is lost isn't sent again: the next read says what stands.
func (self *sidecarAssistantsClouds) turn(ctx context.Context, key string, actId string) (string, error) {
	link := func() *sidecarPublishNameEnclave {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.links[key]
	}()
	if link == nil {
		return SidecarAssistantsNoticeRefused, nil
	}
	// the person asks, so what a computer refused before is tried again
	link.again()
	reply := &sidecar.DaemonAssistantsReply{}
	if err := link.ask(ctx, sidecarAssistantsMethod(actId), sidecarAssistantsCloudParams, reply); err != nil {
		return "", err
	}
	noticeId := sidecarAssistantsNoticeOf(reply)
	if noticeId == "" && actId == SidecarAssistantsActTurnOn && reply.View != nil && reply.View.Here != nil && !reply.View.Here.On {
		// also where the request takes longer to be filed than this call waited
		noticeId = SidecarAssistantsNoticeAsked
	}
	return noticeId, nil
}
