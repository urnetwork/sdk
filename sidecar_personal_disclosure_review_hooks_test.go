//go:build sidecar_testhooks && !ios_extension && !sidecar_http && !js

package sdk

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/urnetwork/sidecar"
)

type testPersonalDisclosureBackend struct {
	sidecar.SidecarStoreBackend
	markCommits atomic.Int64
}

func (self *testPersonalDisclosureBackend) SyncDirectory(path string) error {
	if err := self.SidecarStoreBackend.SyncDirectory(path); err != nil {
		return err
	}
	if strings.HasSuffix(path, "/disclosure/marks.json") {
		self.markCommits.Add(1)
	}
	return nil
}

// Installs a signed synthetic disclosure of the id using the Core policy builder and its test release verifier.
func installTestPersonalDisclosurePolicy(t *testing.T, core *sidecar.Sidecar, id string) {
	t.Helper()
	now := time.Now()
	build, err := sidecar.NewComputePolicyBuilder(nil).Build(&sidecar.ComputePolicyBuildArgs{
		Version: 3, SignedAt: now,
		Changes: &sidecar.ComputePolicyChangeSet{
			Disclosures: []*sidecar.ComputePolicyDisclosureChange{{
				Change: sidecar.ComputePolicyDisclosureFact,
				Disclosure: &sidecar.ComputePolicyDisclosure{
					Id: id, Version: 1,
					Locales: []*sidecar.ComputePolicyDisclosureText{{
						Locale: "en", Summary: "Synthetic disclosure for the test.",
					}},
				},
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	newSigner := func() ssh.Signer {
		t.Helper()
		_, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { clear(key) })
		signer, err := ssh.NewSignerFromKey(key)
		if err != nil {
			t.Fatal(err)
		}
		return signer
	}
	release, policy := newSigner(), newSigner()
	certificate := &ssh.Certificate{
		Key: policy.PublicKey(), CertType: ssh.UserCert, KeyId: "synthetic policy signer",
		ValidPrincipals: []string{sidecar.ComputePolicyNamespace},
		ValidAfter:      uint64(now.Add(-time.Hour).Unix()), ValidBefore: uint64(now.Add(time.Hour).Unix()),
	}
	if err := certificate.SignCert(rand.Reader, release); err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewCertSigner(certificate, policy)
	if err != nil {
		t.Fatal(err)
	}
	signature, err := sidecar.ComputeSshsigSign(rand.Reader, signer, sidecar.ComputePolicyNamespace, build.Document)
	if err != nil {
		t.Fatal(err)
	}
	policies, err := core.ComputePolicyStore()
	if err != nil {
		t.Fatal(err)
	}
	verifier := sidecar.NewComputePolicyVerifierForTest(sidecar.DefaultAttestSettings(), []ssh.PublicKey{release.PublicKey()}, false)
	if _, err := policies.OfferWithVerifierForTest(build.Document, signature, verifier); err != nil {
		t.Fatal(err)
	}
}

func TestSidecarPersonalDisclosureReviewRefusesQueuedActsAfterEqualSignInReturns(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	var backend *testPersonalDisclosureBackend
	owner := newTestTeamEnrolledOwner(t, ctx, func(dir string) sidecar.SidecarStoreBackend {
		store, err := sidecar.NewSidecarOsBackend(dir)
		if err != nil {
			t.Fatal(err)
		}
		backend = &testPersonalDisclosureBackend{SidecarStoreBackend: store}
		return backend
	})
	api, jwt, _ := owner.api(t, ctx, nil)
	store := backTestTeamEnrolledApi(t, api, jwt)
	core := owner.local.Core()
	identity := core.Identity()
	installTestPersonalDisclosurePolicy(t, core, "approvals:auto")

	listener := &testDisclosuresListener{}
	sub := owner.local.AddDisclosuresListener(listener)
	defer sub.Close()
	open := func() (*sidecarPersonalDisclosureReview, *sidecar.ComputeDisclosureView) {
		t.Helper()
		for attempt := 1; ; attempt++ {
			review, err := owner.local.openPersonalDisclosureReview(api, identity.NetworkId.String(), owner.memberId.String(), identity.Generation, "en")
			if err == nil {
				var list sidecar.ComputeDisclosureList
				data, listErr := review.disclosures()
				if listErr == nil {
					if err := json.Unmarshal([]byte(data), &list); err != nil || len(list.Disclosures) == 0 {
						t.Fatalf("the native personal list was not usable: %v", err)
					}
					return review, list.Disclosures[0]
				}
				err = listErr
			}
			if attempt == testTeamEnrolledReadAttempts ||
				(!errors.Is(err, errSidecarDisclosureSignInChanged) && !errors.Is(err, sidecar.ErrMemberTeamScopeRefused)) {
				t.Fatalf("the enrolled sign-in could not open its own disclosure review: %v", err)
			}
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-time.After(testTeamEnrolledReadPause):
			}
		}
	}

	for _, change := range []struct {
		name  string
		apply func() error
	}{
		{name: "API", apply: func() error {
			api.SetByJwt("")
			api.SetByJwt(jwt)
			api.SetNetworkCredentialStore(store)
			return nil
		}},
		{name: "credential store", apply: func() error {
			if err := store.SetByJwt(""); err != nil {
				return err
			}
			return store.SetByJwt(jwt)
		}},
	} {
		review, view := open()
		if review.signIn.store != store {
			t.Fatalf("the %s schedule did not capture the original credential store", change.name)
		}
		marksBefore, noticesBefore := backend.markCommits.Load(), listener.told()
		ready, release, results := make(chan struct{}), make(chan struct{}), make(chan [2]error, 1)
		go func() {
			close(ready)
			<-release
			results <- [2]error{
				review.openShown(view.Id, int64(view.Version), int64(view.Revision), view.Locale),
				review.ackShown(view.Id, int64(view.Version), int64(view.Revision), view.Locale),
			}
		}()
		<-ready
		err := change.apply()
		close(release)
		if err != nil {
			t.Fatalf("could not replace the fixture sign-in through its %s: %v", change.name, err)
		}
		acts := <-results
		if !errors.Is(acts[0], errSidecarDisclosureSignInChanged) || !errors.Is(acts[1], errSidecarDisclosureSignInChanged) {
			t.Fatalf("after replacing the %s sign-in the queued Open and Ack answered %v", change.name, acts)
		}
		if data, err := review.disclosures(); data != "" || !errors.Is(err, errSidecarDisclosureSignInChanged) {
			t.Fatalf("after replacing the %s sign-in the old list was still available: %v", change.name, err)
		}
		if backend.markCommits.Load() != marksBefore || listener.told() != noticesBefore {
			t.Fatalf("after replacing the %s sign-in a stale act committed marks or notified listeners", change.name)
		}
		if now := core.Identity(); now.Generation != identity.Generation || now.SidecarId != identity.SidecarId || now.ClientId != identity.ClientId {
			t.Fatal("the sign-in schedule changed the native enrollment")
		}
	}

	review, view := open()
	marksBefore := backend.markCommits.Load()
	replacement := &testDisclosuresListener{}
	var replacementSub Sub
	sidecar.SetTestHooks(&sidecar.TestHooks{Barrier: func(name, key string) {
		if name == "disclosure.personal.open.after" && key == view.Id && backend.markCommits.Load() == marksBefore+1 {
			api.SetByJwt(jwt)
			api.SetNetworkCredentialStore(store)
			replacementSub = owner.local.AddDisclosuresListener(replacement)
		}
	}})
	err := review.openShown(view.Id, int64(view.Version), int64(view.Revision), view.Locale)
	sidecar.SetTestHooks(nil)
	if replacementSub == nil {
		t.Fatalf("the actor did not turn over after a committed Open: %v", err)
	}
	defer replacementSub.Close()
	if !errors.Is(err, errSidecarDisclosureSignInChanged) || listener.told() != 0 || replacement.told() != 0 {
		t.Fatalf("the earlier sign-in's committed Open notified a listener: %v", err)
	}

	review, view = open()
	marksBefore = backend.markCommits.Load()
	if err := review.openShown(view.Id, int64(view.Version), int64(view.Revision), view.Locale); err != nil {
		t.Fatalf("a new review by the restored sign-in could not open its own text: %v", err)
	}
	if backend.markCommits.Load() != marksBefore+1 || listener.told() != 1 || replacement.told() != 1 {
		t.Fatal("the fresh review's Open did not commit and notify once")
	}
}
