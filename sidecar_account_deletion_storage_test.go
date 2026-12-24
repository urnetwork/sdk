//go:build !ios_extension && !js

package sdk

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/urnetwork/sidecar"
)

// ur.io and the browser extension link the delete-account sheet and not the core, so the sheet reads a plan's limits by
// itself: for every answer of api's it says what the core does.
func TestAccountDeletionStorageReadsLimitsAsTheCore(t *testing.T) {
	storageIds := map[sidecar.StorageMode]string{
		"":                        AccountDeletionStorageNone,
		sidecar.StorageModeHosted: AccountDeletionStorageHosted,
		sidecar.StorageModeIsland: AccountDeletionStorageOwnDevices,
	}
	seen := map[string]int{}
	compare := func(body string) {
		t.Helper()
		var core *sidecar.QuotaLimits
		var read *accountDeletionLimits
		if err := json.Unmarshal([]byte(body), &core); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(body), &read); err != nil {
			t.Fatal(err)
		}
		mode := sidecar.StorageModeOfLimits(core)
		storageId, ok := storageIds[mode]
		if !ok {
			t.Fatalf("%s: the core says %q, which this sheet has no words for", body, mode)
		}
		if read.storageId() != storageId {
			t.Errorf("%s: read as %q, and the core as %q", body, read.storageId(), mode)
		}
		seen[storageId] += 1
	}
	compare(`null`)
	compare(`{}`)
	for _, tier := range []string{"", "free", "pro", "team", "enterprise"} {
		for _, limits := range []string{`{}`, `{"storage":0}`, `{"storage":-1}`, `{"storage":1000}`, `{"other":0}`} {
			for _, hosted := range []string{``, `,"storage_hosted":null`, `,"storage_hosted":true`, `,"storage_hosted":false`} {
				compare(fmt.Sprintf(`{"tier":%q,"limits":%s%s}`, tier, limits, hosted))
			}
		}
	}
	if len(seen) != len(storageIds) {
		t.Fatalf("CONTROL FAILED: the answers read as %v, and each of %d places should have come", seen, len(storageIds))
	}
}
