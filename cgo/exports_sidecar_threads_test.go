// Left open never reports an empty review for a disconnected desktop app. Exercise the
// exported calls directly so a missing error pointer or wrong handle type cannot hide this.
package main

import (
	"strings"
	"testing"

	"github.com/urnetwork/sdk"
)

func TestSidecarThreadsThroughTheAbi(t *testing.T) {
	h := newHandle(&sdk.Sidecar{})
	defer handleRelease(h)
	threads := socketABICall(urnet_sidecar_threads, h)[0].Uint()
	if threads == 0 {
		t.Fatal("no thread controller")
	}
	defer handleRelease(threads)
	if got := socketABICall(urnet_sidecar_threads, threads)[0].Uint(); got != 0 {
		t.Fatal("a thread handle was accepted as a sidecar")
	}
	for _, read := range []any{
		urnet_sidecar_threads_list, urnet_sidecar_threads_folder_coverage, urnet_sidecar_threads_folders, urnet_sidecar_threads_policies,
	} {
		out := socketABIOut(read, 1)
		text := socketABICall(read, threads, out)[0]
		if !text.IsNil() || socketABIError(out) == "" {
			t.Fatal("a disconnected app received a review")
		}
	}
	for _, action := range []any{
		urnet_sidecar_threads_finish, urnet_sidecar_threads_drop, urnet_sidecar_threads_restore,
	} {
		out := socketABIOut(action, 3)
		choice := socketABIBuffer(action, 1, []byte("{\"verb\":\"unknown\"}\x00"))
		digest := socketABIBuffer(action, 2, []byte(strings.Repeat("a", 64)+"\x00"))
		if socketABICall(action, threads, choice, digest, out)[0].Bool() || socketABIError(out) == "" {
			t.Fatal("an invalid action was accepted")
		}
	}
}
