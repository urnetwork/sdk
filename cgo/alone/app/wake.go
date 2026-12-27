//go:build sidecar_alone

package main

// wake.go -- a phone that is woken while its app is closed: the system starts the app behind the others and gives it a wake and the
// time that it may run. Android's app does it in SdkSidecarHost.kt's wakeCore, an iPhone's in SidecarWakes.swift's SidecarAppHostWakes;
// starts_test.go holds the calls here to theirs.

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/urnetwork/sdk"
)

// What the app is given once its work for a wake is over.
type wakeEnd chan *sdk.SidecarWakeResult

func (self wakeEnd) WakeEnded(result *sdk.SidecarWakeResult) { self <- result }

type wakeNotice struct {
	Key      string `json:"key"`
	KindId   string `json:"kind_id"`
	TargetId string `json:"target_id"`
	Link     string `json:"link"`
	Count    int    `json:"count"`
	Quiet    bool   `json:"quiet"`
	ReasonId string `json:"reason_id"`
	PlaceId  string `json:"place_id"`
	// asked just before it is shown
	MayShow bool `json:"may_show"`
}

type wakeResult struct {
	EndId     string        `json:"end_id"`
	Notices   []*wakeNotice `json:"notices"`
	EndedKeys []string      `json:"ended_keys"`
}

// The wake's class, its version, and how long the app may run, in milliseconds.
func (self *app) wake(args []json.RawMessage) (any, error) {
	self.stateLock.Lock()
	host := self.host
	self.stateLock.Unlock()
	if host == nil || len(args) != 3 {
		return nil, errors.New("this app has nothing that a wake is for")
	}
	class, version, millis := "", "", int64(0)
	if err := errors.Join(json.Unmarshal(args[0], &class), json.Unmarshal(args[1], &version), json.Unmarshal(args[2], &millis)); err != nil {
		return nil, err
	}
	budget := time.Duration(millis) * time.Millisecond
	end := make(wakeEnd, 1)
	// what the app asks the phone anew for each wake
	allowNotices(host)
	tellTimeZone(host)
	sub := host.Wake(class, version, budget.Milliseconds(), end)
	defer sub.Close()
	select {
	case ended := <-end:
		result := &wakeResult{EndId: ended.EndId, Notices: []*wakeNotice{}, EndedKeys: []string{}}
		for i := range ended.Notices.Len() {
			notice := ended.Notices.Get(i)
			result.Notices = append(result.Notices, &wakeNotice{
				Key: notice.Key, KindId: notice.KindId, TargetId: notice.TargetId, Link: notice.Link, Count: notice.Count, Quiet: notice.Quiet,
				ReasonId: notice.ReasonId, PlaceId: notice.PlaceId, MayShow: host.MayShowNotice(notice.Key),
			})
		}
		for i := range ended.EndedKeys.Len() {
			result.EndedKeys = append(result.EndedKeys, ended.EndedKeys.Get(i))
		}
		return result, nil
	case <-time.After(budget):
		// the system would have stopped it
		return nil, errors.New("the app isn't done with the wake when its time is over")
	}
}
