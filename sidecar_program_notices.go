//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_program_notices.go -- "Tell me when it finishes" (DESIGN-UI T14,
// Q-UI-99) on this device's core or its daemon: a member's own switch for each
// program, off until they turn it on, and the finishes that wait to be told.

import (
	"context"
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// The daemon's methods (sidecar's program_progress_notifications_daemon.go).
const (
	sidecarControlMethodProgramNotify   = "program.notify"
	sidecarControlMethodProgramFinishes = "program.finishes"
)

type sidecarControlProgramNotifyParams struct {
	Network string `json:"network,omitempty"`
	Program string `json:"program"`
	// left out, only reads the switch
	Notify *bool `json:"notify,omitempty"`
}

type sidecarControlProgramNotifyReply struct {
	Notify *bool `json:"notify"`
}

type sidecarControlProgramFinishesParams struct {
	Network     string                         `json:"network,omitempty"`
	Acknowledge []*sidecar.ProgramFinishNotice `json:"acknowledge,omitempty"`
}

type sidecarControlProgramFinishesReply struct {
	Finishes []*sidecar.ProgramFinishNotice `json:"finishes"`
}

// Whether the member is told when the program finishes. With notify, the
// person's act that turns it on or off, and then the switch as the core has it.
func (self *SidecarPrograms) notifyWithCtx(ctx context.Context, programId string, notify *bool) (bool, error) {
	return traceWithReturnError(func() (bool, error) {
		id, err := sidecarProgramsId(programId)
		if err != nil {
			return false, err
		}
		if local := self.args.local; local != nil {
			notifier, err := local.ProgramFinishNotifier()
			if err != nil {
				return false, err
			}
			if notify != nil {
				if err := notifier.SetNotify(id, *notify); err != nil {
					return false, err
				}
			}
			return notifier.Notify(id)
		}
		remote := self.args.remote
		if remote == nil {
			return false, errSidecarProgramsNoCore
		}
		params := &sidecarControlProgramNotifyParams{Network: sidecarSupportNetwork(remote), Program: id.String(), Notify: notify}
		var reply sidecarControlProgramNotifyReply
		if err := remote.call(ctx, sidecarControlMethodProgramNotify, params, notify != nil, &reply); err != nil {
			return false, err
		}
		if reply.Notify == nil {
			return false, errSidecarProgramsRequest
		}
		return *reply.Notify, nil
	})
}

// Settles the finishes that were told, then the ones that still wait.
func (self *SidecarPrograms) finishesWithCtx(ctx context.Context, told []*sidecar.ProgramFinishNotice) ([]*sidecar.ProgramFinishNotice, error) {
	return traceWithReturnError(func() ([]*sidecar.ProgramFinishNotice, error) {
		if local := self.args.local; local != nil {
			notifier, err := local.ProgramFinishNotifier()
			if err != nil {
				return nil, err
			}
			for _, one := range told {
				if err := notifier.Acknowledge(one); err != nil {
					return nil, err
				}
			}
			return notifier.Pending()
		}
		remote := self.args.remote
		if remote == nil {
			return nil, errSidecarProgramsNoCore
		}
		params := &sidecarControlProgramFinishesParams{Network: sidecarSupportNetwork(remote), Acknowledge: told}
		var result json.RawMessage
		if err := remote.call(ctx, sidecarControlMethodProgramFinishes, params, false, &result); err != nil {
			return nil, err
		}
		reply := &sidecarControlProgramFinishesReply{}
		if err := json.Unmarshal(result, reply); err != nil || reply.Finishes == nil {
			// no list is no answer, and never that nothing waits
			return nil, errSidecarProgramsRequest
		}
		return reply.Finishes, nil
	})
}

// Tells of each finish that this device's core admits. A daemon's, and a core's
// that has no Harness yet, come with the changes of the program list.
func (self *SidecarPrograms) followFinishes(finished func()) Sub {
	if local := self.args.local; local != nil {
		if notifier, err := local.ProgramFinishNotifier(); err == nil {
			if end, err := notifier.AddListener(func(notice *sidecar.ProgramFinishNotice) { finished() }); err == nil {
				return newSub(end)
			}
		}
	}
	return self.AddListener(&sidecarProgramsFollower{listed: func(encoded []byte) { finished() }, heard: func(encoded []byte) {}})
}
