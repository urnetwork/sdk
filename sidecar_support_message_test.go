//go:build !ios_extension && !js

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/urnetwork/sidecar"
)

// Keeps a view of the borrowed bytes so the test can examine them after Send returns.
type testSupportAttachmentBackend struct {
	*testSupportDaemon
	borrowed [][]byte
}

func (self *testSupportAttachmentBackend) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	if sent, ok := params.(*sidecarControlSupportParams); ok {
		for _, file := range sent.Files {
			self.borrowed = append(self.borrowed, file.Data)
		}
	}
	return self.testSupportDaemon.call(ctx, method, params, confirmed, result)
}

func TestSidecarSupportSendClearsDecodedAttachmentBytes(t *testing.T) {
	refusal := &sidecarControlError{Code: -32000, Message: "synthetic refusal"}
	for _, tc := range []struct {
		name    string
		refusal error
	}{
		{name: "queued"},
		{name: "refused", refusal: refusal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			daemon := &testSupportAttachmentBackend{testSupportDaemon: newTestSupportDaemon(map[string]any{
				sidecarControlMethodSupportSend: &sidecarSupportSendAnswer{
					Result: &sidecar.SupportSendResult{Outcome: sidecar.SupportOutcomeQueued, ClientRef: "abcd"},
				},
			})}
			daemon.refusal = tc.refusal
			support := (&Sidecar{remote: daemon}).Support()
			answer, err := support.Send(`{"text":"sample","files":[{"name":"one.txt","data":"c2VsZWN0ZWQ="},null,{"name":"two.txt","data":"ZXhhbXBsZQ=="}]}`)
			if !errors.Is(err, tc.refusal) {
				t.Fatalf("Send error: %v, want %v", err, tc.refusal)
			}
			if tc.refusal == nil {
				var sent sidecarSupportSendAnswer
				if err := json.Unmarshal([]byte(answer), &sent); err != nil || sent.Result == nil || sent.Result.ClientRef != "abcd" {
					t.Fatalf("Send answer: %q, %v", answer, err)
				}
			}
			call := daemon.last(t)
			files := testSupportParamsOf(t, call).Files
			if call.method != sidecarControlMethodSupportSend || !call.confirmed || len(files) != 2 || len(daemon.borrowed) != 2 {
				t.Fatal("Send did not pass the two attachments in a confirmed support call")
			}
			for i, expected := range []struct{ name, data string }{{"one.txt", "selected"}, {"two.txt", "example"}} {
				if files[i].Name != expected.name || string(files[i].Data) != expected.data {
					t.Fatalf("attachment %d changed before the call encoded it", i)
				}
				if len(daemon.borrowed[i]) != len(expected.data) || slices.ContainsFunc(daemon.borrowed[i], func(b byte) bool { return b != 0 }) {
					t.Fatalf("attachment %d's decoded buffer was not cleared", i)
				}
			}
		})
	}
}
