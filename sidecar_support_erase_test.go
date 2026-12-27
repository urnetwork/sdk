//go:build !ios_extension && !js

package sdk

// Support()'s EraseRecord and EraseRecordProgress (sidecar_support_erase.go; QD-1761, AN-48): on the remote backend
// support.erase sent confirmed and erase_progress unconfirmed, each naming the paired network, the daemon's answer
// passed through and its refusal the app's error; on the local backend the core's eraser reached, refusing an item not
// deleted and an id never begun; with no core an error; the method names and params cli's, read from its source; and
// both signatures gomobile's. Synthetic values only.

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// The erasure methods' params a call sent, decoded.
func testSupportEraseParamsOf(t *testing.T, call testSupportDaemonCall) *sidecarControlSupportEraseParams {
	t.Helper()
	params := &sidecarControlSupportEraseParams{}
	if err := json.Unmarshal(call.params, params); err != nil {
		t.Fatal(err)
	}
	return params
}

func TestSidecarSupportEraseRecordRemoteCallsTheDaemonsConfirmMethod(t *testing.T) {
	erasureId := sidecar.NewId()
	daemon := newTestSupportDaemon(map[string]any{
		sidecarControlMethodSupportErase: &sidecar.SupportRecordErasure{
			ErasureId: erasureId, Entry: "100171", State: sidecar.SupportEraseStateErasing, Step: "planned", EntryCount: 3, TeamKeepsRow: true,
		},
		sidecarControlMethodSupportEraseProgress: &sidecar.SupportRecordErasure{
			ErasureId: erasureId, Entry: "100171", State: sidecar.SupportEraseStateDone, EntryCount: 3, ErasedCount: 3, TeamKeepsRow: true,
		},
	})
	support := (&Sidecar{remote: daemon}).Support()

	erasureJson, err := support.EraseRecord("100171")
	if err != nil {
		t.Fatal(err)
	}
	erasure := &sidecar.SupportRecordErasure{}
	if err := json.Unmarshal([]byte(erasureJson), erasure); err != nil || erasure.ErasureId != erasureId || erasure.State != sidecar.SupportEraseStateErasing ||
		!erasure.TeamKeepsRow || erasure.EntryCount != 3 || !strings.Contains(erasureJson, `"team_keeps_row":true`) {
		t.Fatalf("EraseRecord answered %s: %v", erasureJson, err)
	}
	erased := daemon.last(t)
	if params := testSupportEraseParamsOf(t, erased); erased.method != sidecarControlMethodSupportErase || !erased.confirmed ||
		*params != (sidecarControlSupportEraseParams{Network: "the paired network", Entry: "100171"}) {
		t.Fatalf("support.erase took %+v confirmed %v", params, erased.confirmed)
	}

	progressJson, err := support.EraseRecordProgress(erasureId.String())
	if err != nil || !strings.Contains(progressJson, `"state":"done"`) || !strings.Contains(progressJson, `"erased_count":3`) {
		t.Fatalf("EraseRecordProgress answered %s: %v", progressJson, err)
	}
	read := daemon.last(t)
	if params := testSupportEraseParamsOf(t, read); read.method != sidecarControlMethodSupportEraseProgress || read.confirmed ||
		*params != (sidecarControlSupportEraseParams{Network: "the paired network", ErasureId: erasureId.String()}) {
		t.Fatalf("support.erase_progress took %+v confirmed %v", params, read.confirmed)
	}

	// the daemon's refusal is the app's error
	daemon.stateLock.Lock()
	daemon.refusal = &sidecarControlError{Code: -32000, Message: sidecar.ErrSupportEraseNotDeleted.Error()}
	daemon.stateLock.Unlock()
	if _, err := support.EraseRecord("100172"); err == nil || err.Error() != daemon.refusal.Error() {
		t.Fatalf("the daemon's refusal: %v", err)
	}
}

// With no core, local or remote, each call answers an error, never an erasure.
func TestSidecarSupportEraseRecordOnNoCoreAnswersAnError(t *testing.T) {
	support := (&Sidecar{}).Support()
	if answer, err := support.EraseRecord("100171"); !errors.Is(err, errSidecarSupportNoCore) || answer != "" {
		t.Fatalf("EraseRecord with no core: %q, %v", answer, err)
	}
	if answer, err := support.EraseRecordProgress(sidecar.NewId().String()); !errors.Is(err, errSidecarSupportNoCore) || answer != "" {
		t.Fatalf("EraseRecordProgress with no core: %q, %v", answer, err)
	}
}

// The local backend reaches the core's eraser: an item this device has not deleted is refused, nothing erased, a
// malformed entry is the core's not_found, and an erasure id never begun or unreadable is unknown.
func TestSidecarSupportEraseRecordLocalReachesTheCore(t *testing.T) {
	support := newTestSupportEnrolledSidecar(t).Support()
	if answer, err := support.EraseRecord("100171"); answer != "" || !errors.Is(err, sidecar.ErrSupportEraseNotDeleted) {
		t.Fatalf("EraseRecord of an item never deleted: %q, %v", answer, err)
	}
	var refusal *sidecar.SupportRefusalError
	if _, err := support.EraseRecord("not an entry"); !errors.As(err, &refusal) || refusal.Refusal != sidecar.SupportRefusalNotFound {
		t.Fatalf("EraseRecord of a malformed entry: %v", err)
	}
	for _, erasureId := range []string{"", "not an id", sidecar.NewId().String()} {
		if answer, err := support.EraseRecordProgress(erasureId); answer != "" || err == nil {
			t.Fatalf("EraseRecordProgress(%q): %q, %v", erasureId, answer, err)
		}
	}
	if _, err := support.EraseRecordProgress("not an id"); !errors.Is(err, sidecar.ErrSupportEraseUnknown) {
		t.Fatalf("EraseRecordProgress of an unreadable id: %v", err)
	}
}

// The control methods and params the remote backend sends are the daemon's, read from the core's source, so a renamed
// method or field fails here rather than at the daemon, which reads params strictly.
func TestSupportEraseWireMatchesUr(t *testing.T) {
	daemon := testSidecarDeclarations(t, filepath.Join("..", "sidecar", "support_daemon.go"))
	for own, name := range map[string]string{
		sidecarControlMethodSupportErase:         "DaemonMethodSupportErase",
		sidecarControlMethodSupportEraseProgress: "DaemonMethodSupportEraseProgress",
	} {
		if !strings.Contains(daemon[name], strconv.Quote(own)) {
			t.Errorf("%s is not %q: %s", name, own, daemon[name])
		}
	}
	for _, field := range []string{`json:"network,omitempty"`, `json:"entry,omitempty"`, `json:"erasure_id,omitempty"`} {
		if !strings.Contains(daemon["DaemonSupportEraseParams"], field) {
			t.Errorf("DaemonSupportEraseParams lacks %s", field)
		}
	}
}

// Every exported signature the file adds is one gomobile binds (sidecar_accessors_compute_test.go's check).
func TestSupportEraseSignaturesAreGomobileSafe(t *testing.T) {
	findings := testComputeSignatureFindings(t, []string{"sidecar_support_erase.go"}, map[string]string{"Sidecar": "struct", "Sub": "interface"})
	for _, finding := range findings {
		t.Error(finding)
	}
}
