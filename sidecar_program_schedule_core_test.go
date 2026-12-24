//go:build !ios_extension && !js

package sdk

import (
	"testing"
	"time"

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

// Every length of time the form offers is one that the core takes.
func TestScheduleLengthsAreTheCores(t *testing.T) {
	settings := sidecar.DefaultProgramSettings()
	within := func(choices []int64, least time.Duration, most time.Duration, preset time.Duration, minutes int64) {
		t.Helper()
		for _, choice := range choices {
			if length := time.Duration(choice) * time.Minute; length < least || most < length {
				t.Errorf("%s is outside %s to %s", length, least, most)
			}
		}
		if preset != time.Duration(minutes)*time.Minute {
			t.Errorf("starts at %d minutes, the core at %s", minutes, preset)
		}
	}
	within(sidecarScheduleCatchUpChoices, settings.CatchUpMin, settings.CatchUpMax, settings.CatchUpDefault, sidecarScheduleCatchUpMinutes)
	within(sidecarSchedulePauseChoices, settings.PauseLimitMin, settings.PauseLimitMax, settings.PauseLimitDefault, sidecarSchedulePauseMinutes)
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
