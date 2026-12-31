//go:build !ios_extension && !js

package sdk

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

const (
	testHarnessesDesktop = "0190d6b2-0d6f-7000-8000-000000000001"
	testHarnessesLaptop  = "0190d6b2-0d6f-7000-8000-000000000002"
)

func TestSidecarHarnessesAnswer(t *testing.T) {
	answer, err := sidecarHarnessesAnswerOf(`{"harnesses":[],"not_built":["enclaves","probe","reach","agents"]}`)
	if err != nil || len(answer.rows) != 0 || answer.enclavesListed || answer.refused {
		t.Fatalf("an empty list: %+v, %v", answer, err)
	}
	if answer, err = sidecarHarnessesAnswerOf(`{"refusal":{"code":"refused"}}`); err != nil || !answer.refused {
		t.Fatalf("a refusal: %+v, %v", answer, err)
	}
	answer, err = sidecarHarnessesAnswerOf(`{"harnesses":[` +
		`{"id":"device:` + testHarnessesDesktop + `","name":"","kind":"device","state":"unknown","reach":"unknown"},` +
		`{"id":"device:` + testHarnessesLaptop + `","name":"sam` + "\u202e" + `-lap\ntop ","kind":"device","state":"not answering","reach":"unknown"},` +
		`{"id":"enclave:mail","name":"mail","kind":"enclave","state":"unavailable","reach":"unknown"},` +
		`{"id":"enclave:big","name":"big","kind":"enclave","state":"not answering","reach":"denied"}` +
		`],"not_built":["probe"],"extra":true}`)
	if err != nil || len(answer.rows) != 4 || !answer.enclavesListed {
		t.Fatalf("a list: %+v, %v", answer, err)
	}
	shown := []string{}
	for _, row := range answer.rows {
		shown = append(shown, row.Name+" "+row.Status)
	}
	if text := strings.Join(shown, ", "); text != " unknown, sam-lap top not_answering, mail stopped, big denied" {
		t.Errorf("the rows are %q", text)
	}
}

// A page says why the person's own devices are kept apart, and nothing where it does not know the reason.
func TestSidecarHarnessesAnswerSaysWhatDenies(t *testing.T) {
	for deniedBy, says := range map[string]string{
		sidecar.RemoteHarnessDeniedByFeature: SidecarHarnessDeniedByFeature,
		sidecar.RemoteHarnessDeniedByPolicy:  SidecarHarnessDeniedByPolicy,
		"device_not_standing":                SidecarHarnessDeniedByDevice,
		"a later reason":                     "",
		"":                                   "",
	} {
		answer, err := sidecarHarnessesAnswerOf(fmt.Sprintf(`{"harnesses":[{"id":"device:%s","name":"desk","kind":"device",`+
			`"state":"unknown","reach":"denied","denied_by":%q}],"not_built":[]}`, testHarnessesDesktop, deniedBy))
		if err != nil || len(answer.rows) != 1 || answer.rows[0].Status != SidecarHarnessDenied || answer.rows[0].DeniedBy != says {
			t.Errorf("denied by %q: %+v, %v", deniedBy, answer, err)
		}
		// before a network turns on enclaves none of its devices is listed, and the empty list says why
		answer, err = sidecarHarnessesAnswerOf(fmt.Sprintf(`{"harnesses":[],"not_built":[],"devices_denied_by":%q}`, deniedBy))
		if err != nil || len(answer.rows) != 0 || answer.devicesDeniedBy != says || answer.facts().devicesDeniedBy != says {
			t.Errorf("no device listed, for %q: %+v, %v", deniedBy, answer, err)
		}
	}
	// a computer with no unlock opens none of the devices that it lists
	answer, err := sidecarHarnessesAnswerOf(fmt.Sprintf(`{"harnesses":[{"id":"device:%s","name":"desk","kind":"device",`+
		`"state":"reachable","reach":"allowed"}],"not_built":[],"devices_denied_by":%q}`, testHarnessesDesktop, sidecar.HarnessLinkUnlockUnsupported))
	if err != nil || answer.devicesDeniedBy != SidecarUnlockUnsupported || len(answer.rows) != 1 || answer.rows[0].Status != SidecarHarnessReady {
		t.Errorf("a computer with no unlock: %+v, %v", answer, err)
	}
}

func TestSidecarHarnessesAnswerThatCannotBePlacedShowsNothing(t *testing.T) {
	row := `{"id":"device:` + testHarnessesDesktop + `","name":"desk","kind":"device","state":"unknown","reach":"unknown"}`
	agent := `{"id":"` + testHarnessesLaptop + `","name":"review","model":"local","run":"` + testHarnessesDesktop + `","status":"working"}`
	open := `{"id":"device:` + testHarnessesDesktop + `","name":"desk","kind":"device","state":"reachable","reach":"allowed","agents":[` + agent + `]}`
	list := func(rows string) string {
		return `{"harnesses":[` + rows + `],"not_built":[]}`
	}
	answer, err := sidecarHarnessesAnswerOf(list(open + `,{"id":"enclave:desk","name":"desk","kind":"enclave","state":"running","reach":"allowed"}`))
	if err != nil || answer.rows[0].Status != SidecarHarnessWorking || answer.rows[1].Status != SidecarHarnessReady {
		t.Fatalf("hosts that answer: %+v, %v", answer, err)
	}
	if first := answer.rows[0].Agents.Get(0); first.Name != "review" || first.Model != "local" || first.Status != SidecarHarnessAgentWorking || first.AgentId != testHarnessesLaptop {
		t.Fatalf("the agent is %+v", *first)
	}
	for _, answerJson := range []string{
		"", "[]", "null",
		`{"refusal":{"code":"busy"}}`,
		`{"harnesses":[` + row + `]}`,
		`{"harnesses":[` + row + `],"not_built":"enclaves"}`,
		`{"harnesses":["device:` + testHarnessesDesktop + `"],"not_built":[]}`,
		`{"harnesses":[` + row + `],"not_built":[1]}`,
		list(row + "," + row),
		// one device twice, in the two forms of its id
		list(row + "," + strings.Replace(row, testHarnessesDesktop, idDigitsOf(testHarnessesDesktop), 1)),
		list(strings.Replace(row, `"kind":"device"`, `"kind":"phone"`, 1)),
		list(strings.Replace(row, `"state":"unknown"`, `"state":"busy"`, 1)),
		// one that may be attached to was heard of
		list(strings.Replace(row, `"reach":"unknown"`, `"reach":"allowed"`, 1)),
		list(strings.Replace(row, "device:"+testHarnessesDesktop, "enclave:"+testHarnessesDesktop, 1)),
		list(strings.Replace(row, "device:"+testHarnessesDesktop, "device:", 1)),
		list(strings.Replace(row, "device:"+testHarnessesDesktop, "device:a b", 1)),
		list(strings.Replace(row, `,"reach":"unknown"`, "", 1)),
		list(strings.Replace(open, "allowed", "denied", 1)),
		list(strings.Replace(open, "reachable", "not answering", 1)),
		list(strings.Replace(open, "working", "invalid", 1)),
		list(strings.Replace(open, agent, agent+","+agent, 1)),
		list(strings.Replace(open, testHarnessesLaptop, "bad", 1)),
		list(strings.Replace(open, "reachable", "running", 1)),
	} {
		if answer, err := sidecarHarnessesAnswerOf(answerJson); err == nil {
			t.Errorf("%s shows %+v", answerJson, answer)
		}
	}
}

func TestSidecarHarnessKeyReviewIsOfThisDevice(t *testing.T) {
	network, device, reference := sidecar.Id{15: 1}.String(), sidecar.Id{15: 2}.String(), sidecar.Id{15: 3}.String()
	fingerprint := "SHA256:" + base64.RawStdEncoding.EncodeToString(make([]byte, 32))
	preview := func(network string, device string, reference string, purpose string, fingerprint string) string {
		return fmt.Sprintf(`{"reference":%q,"network":%q,"device":%q,"purpose":%q,"fingerprint":%q}`, reference, network, device, purpose, fingerprint)
	}
	review, given, err := sidecarHarnessKeyReviewOf(preview(network, device, reference, "ssh", fingerprint), network, device)
	if err != nil || given != reference || review.networkId != network || review.deviceId != device || review.fingerprint != fingerprint {
		t.Fatalf("the review is %+v, %v", review, err)
	}
	// the same ones in their other form
	review, given, err = sidecarHarnessKeyReviewOf(preview(idDigitsOf(network), idDigitsOf(device), reference, "ssh", fingerprint), network, device)
	if err != nil || given != reference || review.networkId != network || review.deviceId != device {
		t.Fatalf("in the other form the review is %+v, %v", review, err)
	}
	for _, previewJson := range []string{
		preview(idDigitsOf(network), idDigitsOf(network), reference, "ssh", fingerprint),
		preview(network, network, reference, "ssh", fingerprint),
		preview(device, device, reference, "ssh", fingerprint),
		preview(network, device, sidecar.Id{}.String(), "ssh", fingerprint),
		preview(network, device, reference, "sshsig", fingerprint),
		preview(network, device, reference, "ssh", fingerprint+"="),
		preview(network, device, reference, "ssh", "SHA256:AA"),
		preview(network, device, reference, "ssh", strings.TrimPrefix(fingerprint, "SHA256:")),
		// another way to write the same bytes
		preview(network, device, reference, "ssh", strings.TrimSuffix(fingerprint, "A")+"B"),
		"",
	} {
		if review, _, err := sidecarHarnessKeyReviewOf(previewJson, network, device); err == nil {
			t.Errorf("%s was shown as %+v", previewJson, review)
		}
	}
}

func TestSidecarHarnessesSourceWithoutAHarness(t *testing.T) {
	source := newSidecarHarnessesSource(&Sidecar{}, nil)
	here, err := source.here(t.Context())
	if err != nil || here.Status != SidecarHarnessNotOpen || here.AgentCount != 0 {
		t.Fatalf("with no harness: %+v, %v", here, err)
	}
	var readError *sidecarReadError
	if _, err := source.reviewKey(t.Context()); !errors.As(err, &readError) || readError.state != SidecarReadUnavailable {
		t.Fatalf("a key with no harness: %v", err)
	}
}
