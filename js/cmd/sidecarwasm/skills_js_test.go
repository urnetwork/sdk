//go:build js && wasm && sidecar_page

package main

import (
	"slices"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A page's agents find skills and have the shell, and the page keeps no library.
func TestPageAgentsFindSkillsAndHaveAShell(t *testing.T) {
	worker := testPageWorker(t)
	testOpenNetwork(t, worker, sidecar.NewId())
	local := worker.current().local
	skills, err := local.Skills()
	if err != nil {
		t.Fatal(err)
	}
	host, err := skills.Host()
	if err != nil {
		t.Fatal(err)
	}
	if library, err := host.Status(t.Context()); err != nil || library != nil {
		t.Errorf("a page's library: %+v, %v", library, err)
	}
	found, err := host.Find(t.Context(), "count stripes", 3, []*sidecar.SkillEntry{
		{Name: "zebra", Description: "Count stripes", Origin: sidecar.SkillOriginOwn, Text: "Count the stripes of a zebra."},
		{Name: "deploy", Description: "Ship it", Origin: sidecar.SkillOriginOwn, Text: "Ship a release."},
	}, true)
	if err != nil || !slices.ContainsFunc(found, func(skill *sidecar.SkillFound) bool { return skill.Name == "zebra" }) {
		t.Fatalf("a search found %+v, %v", found, err)
	}
	harness, err := local.Harness()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{sidecar.HarnessToolUrBash, sidecar.HarnessToolSkillFind} {
		if _, _, ok := harness.Tools().Tool(name, sidecar.HarnessProfileLocal); !ok {
			t.Errorf("a page's agents have no %s", name)
		}
	}
}
