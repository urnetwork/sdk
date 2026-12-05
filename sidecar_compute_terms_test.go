//go:build !ios_extension && !js

package sdk

// Compute()'s Terms and AcceptTerms (sidecar_compute_terms.go; BAL-M13-03; DESIGN-COMPUTE §15.3, §21.9) on the remote
// backend: Terms answers the daemon's JSON as the core's type writes it; AcceptTerms sends the Confirm method, confirmed,
// with the version the app showed, and answers a refusal as an error naming its code; a version below 1 is refused
// before anything is sent. Synthetic values only.

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// Terms as the daemon answers them: version 3 of the clause published, version 2 accepted.
func testComputeTerms() *sidecar.ComputeTerms {
	return &sidecar.ComputeTerms{
		TermsVersion:    1,
		WebSearchClause: &sidecar.ComputeTermsClause{Version: 3, Text: "A synthetic clause, test only."},
		Accepted: []*sidecar.ComputeTermsAcceptance{{
			Clause: sidecar.ComputeTermsClauseWebSearch, Version: 2, MemberId: sidecar.NewId(),
			AcceptTime: time.Date(2026, 11, 20, 9, 30, 0, 0, time.UTC),
		}},
		MayAccept: true, SearchAccepted: true,
	}
}

// Terms reads the daemon's terms whole, the clause's text and who accepted what and when among them.
func TestSidecarComputeTermsReadsTheDaemons(t *testing.T) {
	terms := testComputeTerms()
	daemon := newTestComputeDaemon(map[string]any{sidecarControlMethodComputeTerms: terms})
	termsJson, err := newSidecarCompute(&sidecarComputeArgs{remote: daemon}).Terms()
	if err != nil {
		t.Fatal(err)
	}
	read := &sidecar.ComputeTerms{}
	if err := json.Unmarshal([]byte(termsJson), read); err != nil {
		t.Fatal(err)
	}
	if read.WebSearchClause == nil || read.WebSearchClause.Text != terms.WebSearchClause.Text || !read.SearchAccepted || read.SearchCurrent ||
		len(read.Accepted) != 1 || read.Accepted[0].MemberId != terms.Accepted[0].MemberId || !read.Accepted[0].AcceptTime.Equal(terms.Accepted[0].AcceptTime) {
		t.Errorf("the terms read %s", termsJson)
	}
	calls := daemon.taken()
	if len(calls) != 1 || calls[0].method != sidecarControlMethodComputeTerms || calls[0].confirmed {
		t.Errorf("the calls: %+v", calls)
	}
}

// AcceptTerms sends compute.terms.accept confirmed, with the version shown; the daemon's refusal answers as an error
// naming its code; a version that is no positive decimal sends nothing.
func TestSidecarComputeAcceptTermsSendsTheVersionShown(t *testing.T) {
	terms := testComputeTerms()
	terms.Accepted[0].Version = terms.WebSearchClause.Version
	daemon := newTestComputeDaemon(map[string]any{sidecarControlMethodComputeTermsAccept: terms})
	compute := newSidecarCompute(&sidecarComputeArgs{remote: daemon})
	if err := compute.AcceptTerms("3"); err != nil {
		t.Fatal(err)
	}
	calls := daemon.taken()
	if len(calls) != 1 || calls[0].method != sidecarControlMethodComputeTermsAccept || !calls[0].confirmed {
		t.Fatalf("the calls: %+v", calls)
	}
	params := &sidecarControlComputeTermsAcceptParams{}
	if err := json.Unmarshal(calls[0].params, params); err != nil || params.Version != 3 {
		t.Errorf("the params: %s", calls[0].params)
	}
	refused := newTestComputeDaemon(map[string]any{
		sidecarControlMethodComputeTermsAccept: &sidecarComputeRefusalReply{Refusal: &sidecarComputeRefusal{Code: sidecar.ComputeRefusalTermsChanged}},
	})
	err := newSidecarCompute(&sidecarComputeArgs{remote: refused}).AcceptTerms("2")
	var refusal *sidecarComputeRefusalError
	if !errors.As(err, &refusal) || refusal.code != sidecar.ComputeRefusalTermsChanged || !strings.Contains(err.Error(), "terms_changed") {
		t.Errorf("a stale version: %v", err)
	}
	empty := newTestComputeDaemon(map[string]any{})
	for _, version := range []string{"0", "-3", "03", "three", "", "3.0"} {
		if err := newSidecarCompute(&sidecarComputeArgs{remote: empty}).AcceptTerms(version); !errors.Is(err, errSidecarComputeRequest) {
			t.Errorf("version %q: %v", version, err)
		}
	}
	if len(empty.taken()) != 0 {
		t.Errorf("a refused version sent %d calls", len(empty.taken()))
	}
	if err := newSidecarCompute(&sidecarComputeArgs{}).AcceptTerms("3"); err == nil {
		t.Error("a Sidecar with no core accepted")
	}
}
