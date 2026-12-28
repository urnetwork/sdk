//go:build !ios_extension && (!js || sidecar_page)

// The app keeps the first resource id through a restart. The wizard owns the running steps and keeps the stack
// record. The listener follows that record by reading cloud.status, submitting cloud.create again only when
// the wizard has stopped (QD-1858 and QD-2013).

package sdk

import (
	"context"
	"fmt"
	"slices"

	"github.com/urnetwork/sidecar"
)

// Starts with a confirmed plan or a read of the stack the app kept. Preserve the last good step on any refusal.
func (self *SidecarCloudSetup) runCreate(ctx context.Context, stackId sidecar.Id, planned *sidecarCloudPlanned, tell func(resource *SidecarCloudResource)) {
	resource := &SidecarCloudResource{ResourceId: sidecarIdOfValue(stackId)}
	var request *sidecar.CloudCreateParams
	var monthlyMicros int64
	if planned != nil {
		resource = sidecarCloudPlannedResource(planned)
		resource.ResourceId = sidecarIdOfValue(stackId)
		monthlyMicros = planned.monthlyMicros
		request = &sidecar.CloudCreateParams{
			NewStackId: &stackId, Plan: *planned.args, Name: planned.name, Services: slices.Clone(planned.services), Store: planned.store,
		}
		tell(resource)
	}
	reattaching := planned == nil
	// why a resumed stack's first read failed, until the wizard answered the resume
	var unread error
	lastStep, asked := resource.Step, false
	for ctx.Err() == nil {
		status, signIn, err := self.createProgress(ctx, stackId, request)
		if err != nil && reattaching && sidecarCloudCodeOf(err) == sidecar.CloudCodeSignIn {
			// Another device's machine reads as one to sign in for, and no sign-in lets this device go on with a create that
			// device began (DESIGN-COMPUTE 11.7). The wizard says which it is, before it asks the cloud anything.
			reattaching, unread, request = false, err, &sidecar.CloudCreateParams{StackId: &stackId}
			continue
		}
		if err == nil && unread != nil {
			if status.Record.Step == sidecar.CloudStepDesignate {
				// nothing was left to go on with, so the sign-in is what the machine needs
				err = unread
			}
			unread = nil
		}
		if err != nil {
			if request != nil && request.NewStackId != nil && sidecarCloudKeyReason(err) != "" {
				// the person said no before there was a record: there is no machine to go on with
				resource.ResourceId = nil
			}
			tell(sidecarCloudFailed(resource, err))
			return
		}
		// An explicit resume can retry a previous failed step. A refusal during this attempt ends the listener.
		if reattaching && status.Record.Step != sidecar.CloudStepDesignate {
			status.Code, status.Message = "", ""
		}
		reattaching = false
		resource = sidecarCloudResourceOf(status)
		resource.MonthlyMicros = monthlyMicros
		if resource.State != sidecarCloudStateCreating {
			tell(resource)
			return
		}
		// once asked, a step waits until it is done, also where a look finds the wizard at work on it
		resource.asks = asked && resource.Step == lastStep || status.Pending == sidecarCloudPendingApproval && resource.Step != SidecarCloudMakeAdmit
		if resource.Step != lastStep || resource.asks != asked {
			lastStep, asked = resource.Step, resource.asks
			tell(resource)
		}
		if status.Running || (request != nil && (status.Pending == sidecarCloudPendingAdmission || status.Pending == sidecarCloudPendingApproval)) {
			select {
			case <-ctx.Done():
				return
			case <-self.after(self.settings.CreatePendingInterval):
			}
		}
		if status.Running {
			request = nil
			continue
		}
		switch status.Pending {
		case "":
			if request != nil {
				tell(sidecarCloudFailed(resource, fmt.Errorf("%w: the wizard stopped without a result", sidecar.ErrCloud)))
				return
			}
		case sidecarCloudPendingAdmission, sidecarCloudPendingApproval:
		case sidecar.CloudPendingSignIn:
			// A read never carries the one-time console URL. Only a confirmed resume can take it.
			if request != nil && signIn == nil {
				tell(sidecarCloudFailed(resource, errSidecarCloudSignInLeft))
				return
			}
			if signIn != nil {
				if err := self.consoleSignIn(ctx, stackId, signIn); err != nil {
					tell(sidecarCloudFailed(resource, err))
					return
				}
			}
		default:
			tell(sidecarCloudFailed(resource, fmt.Errorf("%w: unknown create step", sidecar.ErrCloud)))
			return
		}
		request = &sidecar.CloudCreateParams{StackId: &stackId}
	}
}

// One confirmed create, or an ordinary read while the daemon continues it. No session spans two steps.
func (self *SidecarCloudSetup) createProgress(ctx context.Context, stackId sidecar.Id, request *sidecar.CloudCreateParams) (*sidecar.CloudStackStatus, *sidecar.CloudSignInStart, error) {
	if request == nil {
		status, err := self.status(ctx, stackId)
		return status, nil, err
	}
	wizard, remote, err := self.backend()
	if err != nil {
		return nil, nil, err
	}
	result := &sidecar.CloudCreateResult{}
	if remote == nil {
		result, err = wizard.BeginCreate(ctx, request)
	} else {
		network := sidecarSupportNetwork(remote)
		if request.StackId == nil {
			params := &sidecarControlCloudCreateParams{Network: network, CloudCreateParams: *request}
			err = remote.call(ctx, sidecarControlMethodCloudCreate, params, true, result)
		} else {
			params := &sidecarControlCloudStackParams{Network: network, StackId: &stackId}
			err = remote.call(ctx, sidecarControlMethodCloudCreate, params, true, result)
		}
	}
	if err != nil {
		return nil, nil, err
	}
	if result == nil || result.Record == nil || result.Record.StackId != stackId {
		return nil, nil, fmt.Errorf("%w: the wizard answered another stack", sidecar.ErrCloud)
	}
	status := &sidecar.CloudStackStatus{StackId: stackId, Record: result.Record, Label: result.Label, Holder: result.Holder, Running: result.Running, Pending: result.Pending}
	return status, result.SignIn, nil
}

// Hands a paused AWS creation to the person's browser and returns its answer only to the wizard.
func (self *SidecarCloudSetup) consoleSignIn(ctx context.Context, stackId sidecar.Id, start *sidecar.CloudSignInStart) error {
	if self.owner == nil {
		return errSidecarCloudNoHost
	}
	host := self.owner.cloudSignInHost()
	if host == nil {
		return errSidecarCloudNoHost
	}
	if start.Cloud != sidecar.CloudAws || start.Url == "" || start.SignInId == (sidecar.Id{}) || start.ExpiresMs <= self.now().UnixMilli() {
		return errSidecarCloudSignInLeft
	}
	answer, err := self.openConsole(ctx, host, start, stackId, false)
	if err != nil {
		return err
	}
	_, err = self.finishSignIn(ctx, start.SignInId, answer)
	return err
}
