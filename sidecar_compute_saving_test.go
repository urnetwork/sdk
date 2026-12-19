//go:build !ios_extension && !js

// Device-local savings cannot be asserted by a remote spend reader.
package sdk

import (
	"testing"

	"github.com/urnetwork/sidecar"
)

// Both ordinary and refused legacy replies keep their original scope.
func TestSidecarComputeRemoteWaitSaving(t *testing.T) {
	for _, tc := range []struct {
		reply  map[string]any
		refuse bool
	}{
		{reply: map[string]any{"days": []string{}}},
		{reply: map[string]any{"refusal": map[string]string{"code": "not_allowed"}}},
		{reply: map[string]any{"saved_by_waiting_nano_usd": 1}, refuse: true},
		{reply: map[string]any{"saved_by_waiting_nano_usd": nil}, refuse: true},
	} {
		remote := newTestComputeDaemon(map[string]any{sidecarControlMethodComputeSpend: tc.reply})
		client := newSidecarCompute(&sidecarComputeArgs{remote: remote})
		reply, err := client.Spend(`{"by":"model"}`)
		if (err != nil) != tc.refuse || (reply == "") != tc.refuse || len(remote.taken()) != 1 {
			t.Fatal(tc, reply, err)
		}
	}
}

// A paired daemon may show an older schedule but cannot claim a
// saving on the phone, even if the claimed amount is null.
func TestProgramsShowRemoteWaitSaving(t *testing.T) {
	id := sidecar.NewId()
	for _, tc := range []struct {
		row    map[string]any
		refuse bool
	}{
		{row: map[string]any{"program_id": id.String()}},
		{row: map[string]any{"program_id": id.String(), "saved_by_waiting_nano_usd": 1}, refuse: true},
		{row: map[string]any{"program_id": id.String(), "saved_by_waiting_nano_usd": nil}, refuse: true},
	} {
		daemon := newTestComputeDaemon(map[string]any{sidecarControlMethodProgramShow: map[string]any{"schedule": tc.row}})
		remote := newSidecarPrograms(&sidecarComputeArgs{ctx: t.Context(), remote: daemon})
		page, err := remote.Show(id.String())
		if (err != nil) != tc.refuse || (page == "") != tc.refuse || len(daemon.taken()) != 1 {
			t.Fatal(tc, page, err)
		}
	}
}
