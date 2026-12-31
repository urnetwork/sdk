package sdk

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// The parts of the ingress dns hand-off the tunnel tests can't see
// (device_remote_ingress_dns.go): what the tunnel's copy of the space stores,
// the queue while the tunnel is down and across syncs, the stale snapshot
// guard, the callback's lifetime, and the hosted guard.

// The bytes of every file under `dir`, by path.
func ingressDnsTestPathContents(t *testing.T, dir string) map[string]string {
	t.Helper()
	pathContents := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type().IsRegular() {
			content, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			pathContents[path] = string(content)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return pathContents
}

// A snapshot older than the one queued is dropped: a slower caller can deliver
// it after a newer change, and the device must end on the newest.
func TestDeviceRemoteDropsAStaleIngressDnsSnapshot(t *testing.T) {
	appSpace, byJwt := newSavedSettingsTestSpace(t)
	deviceRemote := newTestDeviceRemoteWithNoServiceInSpace(t, appSpace, byJwt)
	_, revision := appSpace.ingressDnsAndRevision()

	deviceRemote.ingressDnsChangedInSpace(&DeviceRemoteIngressDns{CountryCode: "cn"}, revision+2)
	deviceRemote.ingressDnsChangedInSpace(&DeviceRemoteIngressDns{CountryCode: ""}, revision+1)
	request := deviceRemote.takeSyncRequest()
	if !request.State.IngressDns.IsSet || request.State.IngressDns.Value.CountryCode != "cn" {
		t.Fatal("the stale snapshot replaced the newer one")
	}
	if queuedRevision := deviceRemote.ingressDnsRevisionMonitor.Value(); queuedRevision != revision+2 {
		t.Fatalf("the hand-off loop watches revision %d, expected %d", queuedRevision, revision+2)
	}
}
