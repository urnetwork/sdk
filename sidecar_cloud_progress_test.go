//go:build !ios_extension && !js

// The app's progress, restart and project picker over a scripted control session (QD-1857, QD-1858, QD-2013).

package sdk

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// A running create only needs reads. The app can keep the stack id even if it leaves at the first callback.
func TestSidecarCloudPollsChosenStack(t *testing.T) {
	var stackId sidecar.Id
	polls := 0
	daemon := newTestCloudDaemon(func(method string, params json.RawMessage, confirmed bool) (any, error) {
		request := &struct {
			NewStackId *sidecar.Id `json:"new_stack_id"`
			StackId    *sidecar.Id `json:"stack_id"`
			sidecar.CloudPlanArgs
		}{}
		if err := json.Unmarshal(params, request); err != nil {
			return nil, err
		}
		switch method {
		case "cloud.plan":
			return testCloudPlanReply(&request.CloudPlanArgs), nil
		case "cloud.create":
			if !confirmed || request.NewStackId == nil || request.StackId != nil || stackId != (sidecar.Id{}) {
				return nil, errors.New("the confirmed call needs a fresh new_stack_id")
			}
			stackId = *request.NewStackId
			return map[string]any{"record": &sidecar.CloudStackRecord{StackId: stackId}, "running": true}, nil
		case "cloud.status":
			if confirmed || request.StackId == nil || *request.StackId != stackId {
				return nil, errors.New("the poll needs just its stack_id")
			}
			polls += 1
			step := sidecar.CloudStepCreate
			if polls == 2 {
				step = sidecar.CloudStepDesignate
			}
			return map[string]any{"record": &sidecar.CloudStackRecord{StackId: stackId, Step: step}, "running": polls < 2}, nil
		}
		return nil, errors.New("unexpected method")
	})
	setup := newSidecarCloudSetup(&sidecarComputeArgs{remote: daemon}, nil)
	defer setup.close()
	wake := make(chan time.Time)
	close(wake)
	setup.after = func(time.Duration) <-chan time.Time { return wake }
	listener := newTestCloudListener()
	setup.Create(testCloudPlan(t, setup, testCloudSpec()).PlanId, listener)
	first := listener.next(t)
	if first.ResourceId == nil || first.Step != sidecar.CloudStepInvite {
		t.Fatalf("no recoverable id on first callback: %+v", first)
	}
	boot := listener.next(t)
	if boot.Step != sidecar.CloudStepBoot || boot.ResourceId == nil || *boot.ResourceId != *first.ResourceId {
		t.Fatalf("the VM's boot: %+v", boot)
	}
	done := listener.next(t)
	setup.running.Wait()
	if stackId == (sidecar.Id{}) || *first.ResourceId != *sidecarIdOfValue(stackId) ||
		done.State != sidecarCloudStateRunning || !slices.Equal(daemon.methods(), []string{"cloud.plan", "cloud.create", "cloud.status", "cloud.status"}) {
		t.Fatalf("the stack and its calls: %+v, %v", done, daemon.methods())
	}
}

// On a new setup handle, reattach to a stopped stack without a plan. Only its resume goes confirmed.
func TestSidecarCloudResumesById(t *testing.T) {
	stackId := sidecar.NewId()
	daemon := newTestCloudDaemon(func(method string, params json.RawMessage, confirmed bool) (any, error) {
		request := &struct {
			NewStackId *sidecar.Id `json:"new_stack_id"`
			StackId    *sidecar.Id `json:"stack_id"`
		}{}
		if err := json.Unmarshal(params, request); err != nil || request.NewStackId != nil || request.StackId == nil || *request.StackId != stackId {
			return nil, errors.New("reattach by id alone")
		}
		if method == "cloud.status" && !confirmed {
			return &sidecar.CloudStackStatus{Record: &sidecar.CloudStackRecord{StackId: stackId, Step: sidecar.CloudStepEvidence}}, nil
		}
		if method == "cloud.create" && confirmed {
			return &sidecar.CloudCreateResult{Record: &sidecar.CloudStackRecord{StackId: stackId, Step: sidecar.CloudStepDesignate}}, nil
		}
		return nil, errors.New("unexpected method")
	})
	setup := newSidecarCloudSetup(&sidecarComputeArgs{remote: daemon}, nil)
	defer setup.close()
	restarter, ok := any(setup).(interface {
		Resume(resourceId *Id, listener SidecarCloudListener)
	})
	if !ok {
		t.Fatal("an app restart cannot resume a stack by id")
	}
	listener := newTestCloudListener()
	restarter.Resume(sidecarIdOfValue(stackId), listener)
	hearing := listener.next(t)
	if hearing.Step != sidecar.CloudStepAdmit || hearing.State != sidecarCloudStateCreating {
		t.Fatalf("the stopped stack: %+v", hearing)
	}
	done := listener.next(t)
	if done.State != sidecarCloudStateRunning || !slices.Equal(daemon.methods(), []string{"cloud.status", "cloud.create"}) {
		t.Fatalf("the resumed stack and its calls: %+v, %v", done, daemon.methods())
	}
}

// A machine this device keeps no credential for reads as one to sign in for. Its resume says instead what no sign-in
// changes, that the device which began the create goes on with it, and a finished one still asks for the sign-in.
func TestSidecarCloudResumeOfAnotherDevicesStack(t *testing.T) {
	stackId := sidecar.NewId()
	for _, c := range []struct {
		create error
		want   string
	}{
		{create: &sidecarControlError{Message: "CLOUD_INVALID: create resumes on the device that began it"}, want: sidecar.CloudCodeInvalid},
		{want: sidecar.CloudCodeSignIn},
	} {
		daemon := newTestCloudDaemon(func(method string, params json.RawMessage, confirmed bool) (any, error) {
			if method == sidecarControlMethodCloudStatus {
				return nil, &sidecarControlError{Message: "CLOUD_SIGN_IN: this device keeps no Google Cloud credential for the stack"}
			}
			if method != sidecarControlMethodCloudCreate || !confirmed {
				return nil, errors.New("unexpected method")
			}
			if c.create != nil {
				return nil, c.create
			}
			return &sidecar.CloudCreateResult{Record: &sidecar.CloudStackRecord{StackId: stackId, Step: sidecar.CloudStepDesignate}}, nil
		})
		setup := newSidecarCloudSetup(&sidecarComputeArgs{remote: daemon}, nil)
		listener := newTestCloudListener()
		setup.Resume(sidecarIdOfValue(stackId), listener)
		failed := listener.next(t)
		setup.running.Wait()
		setup.close()
		if failed.State != sidecarCloudStateFailed || failed.Code != c.want ||
			!slices.Equal(daemon.methods(), []string{sidecarControlMethodCloudStatus, sidecarControlMethodCloudCreate}) {
			t.Errorf("the resume answered %+v after %v, want %s", failed, daemon.methods(), c.want)
		}
	}
}

// The setup token stays at the adapter. Only an offered choice on this open sign-in can finish it.
func TestSidecarCloudPicksOfferedProject(t *testing.T) {
	const redirect = "https://signin.sdktest.example/back?code=synthetic"
	const project = "synthetic-project"
	signInId := sidecar.NewId()
	now := time.Unix(1_800_000_000, 0)
	expires := now.Add(time.Minute).UnixMilli()
	daemon := newTestCloudDaemon(func(method string, params json.RawMessage, confirmed bool) (any, error) {
		request := &struct {
			SignInId    sidecar.Id `json:"sign_in_id"`
			RedirectUrl string     `json:"redirect_url"`
			Answer      string     `json:"answer"`
		}{}
		if err := json.Unmarshal(params, request); err != nil || confirmed {
			return nil, errors.New("a sign-in is a control call")
		}
		switch method {
		case "cloud.sign_in_begin":
			return &sidecar.CloudSignInStart{SignInId: signInId, Cloud: sidecar.CloudGcp, Url: "https://signin.sdktest.example/start", ExpiresMs: expires}, nil
		case "cloud.projects":
			if request.SignInId != signInId || request.RedirectUrl != redirect {
				return nil, errors.New("the projects need their sign-in")
			}
			enabled := true
			return []*sidecar.CloudProject{{Id: project, Name: "Example", BillingEnabled: &enabled}}, nil
		case "cloud.sign_in_end":
			answer := map[string]string{}
			if request.SignInId != signInId || json.Unmarshal([]byte(request.Answer), &answer) != nil ||
				answer["project"] != project || answer["redirect_url"] != "" || len(answer) != 2 {
				return nil, errors.New("only the project goes back after listing")
			}
			return &sidecar.CloudCredential{Cloud: sidecar.CloudGcp, Account: project}, nil
		}
		return nil, errors.New("unexpected method")
	})
	owner := &Sidecar{}
	owner.SetConnectHost(&testCloudConnectHost{answer: redirect})
	setup := newSidecarCloudSetup(&sidecarComputeArgs{remote: daemon}, owner)
	defer setup.close()
	setup.now = func() time.Time { return now }
	picker, ok := any(setup).(interface {
		Projects(callback SidecarBytesCallback)
		SignInProject(signInId *Id, project string, callback SidecarResultCallback)
	})
	if !ok {
		t.Fatal("the app cannot pick a Google Cloud project")
	}
	callback, answer := testCloudCallback[*SidecarBytes](t)
	picker.Projects(callback)
	reply, err := answer()
	if err != nil || reply == nil || !reply.Ok || strings.Contains(string(reply.Data), "synthetic/back") || strings.Contains(string(reply.Data), "code=") {
		t.Fatalf("the project list: %+v, %v", reply, err)
	}
	list := &struct {
		SignInId  sidecar.Id              `json:"sign_in_id"`
		ExpiresMs int64                   `json:"expires_ms"`
		Projects  []*sidecar.CloudProject `json:"projects"`
	}{}
	if err := json.Unmarshal(reply.Data, list); err != nil || list.SignInId != signInId || list.ExpiresMs != expires ||
		len(list.Projects) != 1 || list.Projects[0].Id != project || list.Projects[0].BillingEnabled == nil || !*list.Projects[0].BillingEnabled {
		t.Fatalf("the listed choice: %+v, %v", list, err)
	}
	pick := func(name string) *SidecarResult {
		return testCloudResult(t, func(callback SidecarResultCallback) {
			picker.SignInProject(sidecarIdOfValue(signInId), name, callback)
		})
	}
	if result := pick("foreign-project"); result.Ok || len(daemon.taken()) != 2 {
		t.Fatalf("an unlisted choice: %+v", result)
	}
	if result := pick(project); !result.Ok || result.Value != project {
		t.Fatalf("the offered choice: %+v", result)
	}
	if result := pick(project); result.Ok || len(daemon.taken()) != 3 {
		t.Fatalf("a spent sign-in: %+v", result)
	}
}
