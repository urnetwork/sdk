//go:build !ios_extension && !js

package sdk

import (
	"testing"

	"github.com/urnetwork/sidecar"
)

// The controls read exactly the times the core does.
func TestScheduleTriggersAreTheCores(t *testing.T) {
	for text, fits := range testScheduleTriggers {
		if _, err := sidecar.ParseProgramTrigger(text, "UTC", nil); (err == nil) != fits {
			t.Errorf("%q: %v", text, err)
		}
	}
}

// The core reads the options a form makes.
func TestScheduleOptionsAreTheCores(t *testing.T) {
	draft := testScheduleDraft()
	options, ok := draft.options()
	if !ok {
		t.Fatalf("problems: %v", draft.problems())
	}
	read, err := sidecar.ParseProgramScheduleDraft(options.encode())
	if err != nil {
		t.Fatal(err)
	}
	if read.Trigger != "daily 09:00 due 10:00" || read.Zone != "UTC" || read.Runner != testProgramId(91) || !read.CheapestBy ||
		read.RunBudgetNanoUsd != 500_000_000 || read.MonthBudgetNanoUsd != 10_000_000_000 || len(read.Tools) != 1 || len(read.Scope.FinishThreads) != 1 {
		t.Fatalf("%+v", read)
	}
}
