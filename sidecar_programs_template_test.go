//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

// End-to-end contract of the programs facade with a recording control backend.

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// The gallery is offline. The preview is read-only. Install binds the shown digest.
func TestProgramsTemplateGalleryAndInstall(t *testing.T) {
	calls := 0
	daemon := newTestingListenersDaemon(nil)
	daemon.handle = func(ctx context.Context, name string, params json.RawMessage, confirmed bool) (any, error) {
		calls++
		var request sidecar.ProgramTemplateRequest
		if json.Unmarshal(params, &request) != nil || request.Template != "guardrails" || request.Repository != "acme/service" {
			return nil, sidecar.ErrProgramInvalid
		}
		if name == sidecar.DaemonMethodProgramTemplatePreview && !confirmed {
			return &sidecar.ProgramTemplatePreview{Version: "1.0", PreviewSha256: "synthetic-preview"}, nil
		}
		if name == sidecar.DaemonMethodProgramTemplateInstall && confirmed && request.PreviewSha256 == "synthetic-preview" {
			return &sidecar.ProgramTemplateResult{Pending: "pending"}, nil
		}
		return nil, errors.New("unexpected method")
	}
	remote := newSidecarPrograms(&sidecarComputeArgs{ctx: t.Context(), remote: daemon})
	data, err := remote.Templates()
	var rows []sidecar.ProgramTemplateRow
	if err != nil || json.Unmarshal([]byte(data), &rows) != nil || len(rows) != 6 || calls != 0 {
		t.Fatalf("gallery %s %v", data, err)
	}
	const request = `{"template":"guardrails","repository":"acme/service"}`
	preview, err := remote.Preview(request)
	if err != nil || !strings.Contains(preview, "synthetic-preview") {
		t.Fatalf("preview %s %v", preview, err)
	}
	if _, err := remote.Install(request); !errors.Is(err, errSidecarProgramsRequest) || calls != 1 {
		t.Fatal("install missing digest", err)
	}
	if _, err := remote.Preview(`{"template":"guardrails","network":"elsewhere"}`); !errors.Is(err, errSidecarProgramsRequest) || calls != 1 {
		t.Fatal("cross-network preview", err)
	}
	install, err := remote.Install(`{"template":"guardrails","repository":"acme/service","preview_sha256":"synthetic-preview"}`)
	if err != nil || !strings.Contains(install, "pending") || calls != 2 {
		t.Fatalf("install %s %v calls %d", install, err, calls)
	}
}
