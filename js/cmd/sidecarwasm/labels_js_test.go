//go:build js && wasm && sidecar_page

package main

import (
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
)

// A page reads its network's label under the host list's user root, as the apps do, once: the member's own device, and one
// with no member operations, whose addresses are spelled under it too (network_label_js.go).
func TestPageNetworkLabelIsReadByTheMembersDevice(t *testing.T) {
	list, err := sidecar.SidecarHostListV1()
	if err != nil {
		t.Fatal(err)
	}
	for _, memberDevice := range []bool{true, false} {
		installTestPageWebSocket(t)
		worker := testPageWorker(t)
		if _, err := worker.open(&pageOpenConfig{NetworkId: sidecar.NewId().String(), MemberId: testMemberId.String(), Urls: testPageServiceUrls(), MemberDevice: memberDevice}); err != nil {
			t.Fatal(err)
		}
		network := worker.current()
		if network.settings.UserRoot == "" || network.settings.UserRoot != list.UserRoot {
			t.Fatalf("the page keeps its label under %q, not %q", network.settings.UserRoot, list.UserRoot)
		}
		remove, err := network.local.AddComponent(network.local.NewNetworkLabelRefreshComponent(nil))
		if err == nil {
			remove()
		}
		if err == nil {
			t.Fatalf("a page with member device %v reads no label", memberDevice)
		}
	}
}

// Once the member's own page is enrolled, it reads its network's label from api and names a repo by it, so a file's
// address another device wrote selects its repo here.
func TestPageNamesReposByTheNetworksLabel(t *testing.T) {
	installTestPageWebSocket(t)
	networkId, reads := sidecar.NewId(), &atomic.Int32{}
	network, _ := testEnrolledPage(t, &pageOpenConfig{NetworkId: networkId.String(), Urls: testPageServiceUrls(), MemberDevice: true}, func(request *http.Request) (string, bool) {
		if request.Method != http.MethodGet || request.URL.Path != "/sidecar/label" {
			return "", false
		}
		reads.Add(1)
		return fmt.Sprintf(`{"network_id":%q,"label":"brave-heron-12"}`, networkId), true
	})
	landed := make(chan struct{}, 1)
	remove := network.local.AddNameZonesCallback(func() {
		select {
		case landed <- struct{}{}:
		default:
		}
	})
	defer remove()
	repoId := sidecar.NewId()
	named := func() string {
		return network.local.EvsRepoRemotes(nil, map[sidecar.Id]protocol.RepoKind{repoId: protocol.RepoKind_REPO_KIND_GENERAL})[repoId].Url
	}
	want := (&sidecar.GitRemoteUrl{Network: "brave-heron-12", RepoId: repoId}).String()
	late := time.After(20 * time.Second)
	for named() != want {
		select {
		case <-landed:
		case <-late:
			_, err := network.local.NetworkLabels()
			t.Fatalf("the page names the repo %q after %d reads of the label (%v, %+v), want %q", named(), reads.Load(), err, network.local.Status(), want)
		}
	}
}
