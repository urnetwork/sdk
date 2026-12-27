//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_programs_view_source.go -- the program list's controller on this
// device's core or its daemon.

import (
	"context"
	"errors"
)

type sidecarProgramsCoreSource struct {
	sidecarViewMember
	programs *SidecarPrograms
}

func newSidecarProgramsSource(owner *Sidecar, api *Api) sidecarProgramsSource {
	return &sidecarProgramsCoreSource{
		sidecarViewMember: newSidecarViewMember(owner, api),
		programs:          owner.Programs(),
	}
}

func (self *sidecarProgramsCoreSource) list(ctx context.Context) ([]byte, error) {
	encoded, err := self.programs.listWithCtx(ctx, `{"status":true}`)
	if err != nil {
		return nil, sidecarProgramsReadError(err)
	}
	return []byte(encoded), nil
}

// What a screen tells apart of a failed read. The rest is a read that failed.
func sidecarProgramsReadError(err error) error {
	switch {
	case errors.Is(err, errSidecarProgramsNoCore):
		return &sidecarReadError{state: SidecarReadUnavailable}
	case errors.Is(err, errSidecarRemoteOffline):
		return &sidecarReadError{offline: true}
	}
	return err
}

// The wrapper's answer, or its error as a screen tells it apart.
func sidecarProgramsAnswer(encoded string, err error) ([]byte, error) {
	if err != nil {
		return nil, sidecarProgramsReadError(err)
	}
	return []byte(encoded), nil
}

func sidecarProgramsActed(err error) error {
	_, err = sidecarProgramsAnswer("", err)
	return err
}

// The calls of one follow. Its methods are the core's listeners'.
type sidecarProgramsFollower struct {
	listed func(encoded []byte)
	heard  func(encoded []byte)
}

func (self *sidecarProgramsFollower) OnChange(changeJson string) {
	self.listed([]byte(changeJson))
}

func (self *sidecarProgramsFollower) OnStatus(statusJson string) {
	self.heard([]byte(statusJson))
}

func (self *sidecarProgramsCoreSource) follow(listed func(encoded []byte), heard func(encoded []byte)) (Sub, error) {
	follower := &sidecarProgramsFollower{listed: listed, heard: heard}
	statuses, err := self.programs.Subscribe("", follower)
	if err != nil {
		return nil, err
	}
	changes := self.programs.AddListener(follower)
	return newSub(func() {
		changes.Close()
		statuses.Close()
	}), nil
}

func (self *sidecarProgramsCoreSource) favorite(ctx context.Context, programId string, favorite bool) error {
	return self.programs.Favorite(programId, favorite)
}

func (self *sidecarProgramsCoreSource) stop(ctx context.Context, programId string) error {
	return self.programs.Stop(programId)
}
