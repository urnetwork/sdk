//go:build sidecar_alone

package main

// rest.go -- what an app does itself around the screens of support, feedback and the account's end, step by step as its own
// code does it. The source beside a step is that code's.

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sdk"
)

// The app's log files, from which the feedback form takes its logs.
func (self *app) openLogs() error {
	directory := filepath.Join(self.config.Directory, "logs")
	switch self.config.App {
	case "windows", "linux":
		// windows app/src/Common/Sdk.cpp, linux app/src/SdkHost.cpp: setLogDir
		if err := os.MkdirAll(directory, 0o700); err != nil {
			return err
		}
		return sdk.SetLogDir(directory)
	}
	// android MainApplication.kt, apple NetworkApp.swift: setLogDirForProcess
	return sdk.SetLogDirForProcess(directory, "app")
}

type feedbackForm struct {
	Text  string `json:"text"`
	Stars int    `json:"stars"`
	Logs  bool   `json:"logs"`
}

type sentFeedback struct {
	Id string `json:"id"`
	// a FeedbackLogUploadOutcome* value, "" where no logs were asked for
	Logs string `json:"logs"`
}

// The feedback form's Send: the words first, then the logs to the feedback that the server made of them.
func (self *app) sendFeedback(args []json.RawMessage) (any, error) {
	form, err := argument[feedbackForm](args)
	if err != nil {
		return nil, err
	}
	words := sdk.FeedbackSendArgsForForm(form.Text, form.Stars, "")
	if words == nil {
		return nil, errors.New("the form has nothing to send")
	}
	sent, err := awaitApi(func(callback connect.ApiCallback[*sdk.FeedbackSendResult]) {
		self.space.GetApi().SendFeedback(words, callback)
	})
	if err != nil {
		return nil, err
	}
	feedback := &sentFeedback{Id: sent.FeedbackId.String()}
	if !form.Logs {
		return feedback, nil
	}
	uploaded, err := self.uploadLogs(feedback.Id)
	message := ""
	if err != nil {
		message = err.Error()
	}
	feedback.Logs = sdk.FeedbackLogUploadOutcomeFor(uploaded, message)
	return feedback, nil
}

// linux app/src/TunnelPolicy.hpp: kDeviceMemoryTargetByteCount. windows app/src/Common/Sdk.cpp: DeviceMemoryTargetByteCount
const serviceMemoryByteCount = 128 * 1024 * 1024

func (self *app) uploadLogs(feedbackId string) (*sdk.UploadLogsResult, error) {
	upload := self.space.GetApi().UploadLogs
	switch self.config.App {
	case "android":
		// app/ui/feedback/FeedbackViewModel.kt: device.uploadLogs
		upload = self.device.(*sdk.DeviceLocal).UploadLogs
	case "windows", "linux":
		// the app's own service, which it asks first and which is no program of these tests, has no device yet and makes one
		// as the app's: windows app/src/Service/TunnelController.cpp, linux app/src/daemon/TunnelHost.cpp, UploadLogsOnDevice
		local := self.space.GetAsyncLocalState().GetLocalState()
		service, err := sdk.NewDeviceLocalWithMemoryTarget(self.space, local.GetByClientJwt(), "a person's "+self.config.App, self.config.App,
			"alone", local.GetInstanceId(), false, nil, serviceMemoryByteCount)
		if err != nil {
			return nil, err
		}
		defer service.Close()
		upload = service.UploadLogs
	}
	// apple app/network/Main/Feedback/FeedbackLogUpload.swift: the app's own api while no tunnel runs
	return awaitApi(func(callback connect.ApiCallback[*sdk.UploadLogsResult]) {
		go func() {
			if err := upload(feedbackId, callback); err != nil {
				callback.Result(nil, err)
			}
		}()
	})
}

// The sign-in screen's answer to an address and its password: whether an account takes them. Nobody is signed in by it.
func (self *app) isTaken(args []json.RawMessage) (any, error) {
	form, err := argument[signInArgs](args)
	if err != nil {
		return nil, err
	}
	result, err := awaitApi(func(callback connect.ApiCallback[*sdk.AuthLoginWithPasswordResult]) {
		self.space.GetApi().AuthLoginWithPassword(&sdk.AuthLoginWithPasswordArgs{UserAuth: form.Address, Password: form.Password, VerifyOtpNumeric: true}, callback)
	})
	if err != nil {
		return nil, err
	}
	return result.Error == nil && (result.Network != nil || result.VerificationRequired != nil), nil
}

// Delete, once the person confirmed it: the server deletes the account, then the device what it keeps of it, and the app
// signs out. Android's MainApplication.kt and apple's DeletedNetwork.swift: eraseDeletedNetwork, then logout. Windows'
// AppController.cpp and linux' MainWindow.cpp: on_erase_deleted, then logout.
func (self *app) deleteAccount() (any, error) {
	self.stateLock.Lock()
	api, signedIn := self.space.GetApi(), self.running
	self.stateLock.Unlock()
	if signedIn == nil {
		return nil, errors.New("nobody is signed in")
	}
	deleted, err := awaitApi(func(callback connect.ApiCallback[*sdk.NetworkDeleteResult]) { api.NetworkDelete(callback) })
	if err != nil {
		return nil, err
	}
	if deleted.Error != nil {
		return nil, errors.New(deleted.Error.Message)
	}
	erased := make(resultCallback, 1)
	if running, ok := signedIn.(*hostSidecar); ok {
		running.host.EraseDeletedNetwork(deleted.DeletedNetworkId, erased)
	} else if owner := signedIn.sidecar(); owner != nil {
		owner.EraseDeletedNetwork(api, deleted.DeletedNetworkId, erased)
	} else {
		return nil, errors.New("the app has no Sidecar to erase")
	}
	var result *sdk.SidecarResult
	select {
	case result = <-erased:
	case <-time.After(callTimeout):
		return nil, errors.New("the erase has not answered")
	}
	api.SetByJwt("")
	if err := self.space.GetAsyncLocalState().GetLocalState().Logout(); err != nil {
		return nil, err
	}
	err = self.quit()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.device, self.shell, self.running, self.views = nil, nil, nil, map[int64]reflect.Value{}
	return result, err
}

// Every app's part of the row "This device's logs" on its page Support: the lines that an app's other process still holds are
// written down first. This app has no other process. SupportViewModel.kt, SupportDeviceLogs.swift, SupportScreen.cpp
type ownLogs struct{}

func (self ownLogs) PrepareDeviceLogs() string { return "" }
