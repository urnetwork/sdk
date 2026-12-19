//go:build !ios_extension && !js

// A member can edit Settings › Agents before opening a bot. Reading or
// changing preferences must not create a host or replace a foreground one.
package sdk

// Only personal settings are available here. The private view shares
// the Sidecar's lifetime, backend and verified member checks.
type SidecarHarnessPreferences struct {
	view *SidecarHarness
}

// Get this Sidecar's settings without attaching a run, an event stream or
// a workspace. Access stays on the selected account until Sidecar.Close.
func (self *Sidecar) HarnessPreferences() *SidecarHarnessPreferences {
	preferences, _ := traceWithReturn(func() *SidecarHarnessPreferences {
		return sidecarComputeWrapperOf(self, &self.harnessPreferences, func(args *sidecarComputeArgs) *SidecarHarnessPreferences {
			return &SidecarHarnessPreferences{view: &SidecarHarness{args: args}}
		})
	})
	return preferences
}

// Retain the original lifecycle. No method may restart a closed backend.
func (self *SidecarHarnessPreferences) current() (*SidecarHarness, error) {
	if self == nil || self.view == nil {
		return nil, errSidecarHarnessNoCore
	}
	if err := self.view.ctx().Err(); err != nil {
		return nil, err
	}
	return self.view, nil
}

// Read the member's text, deadline defaults and parallel choices.
func (self *SidecarHarnessPreferences) Instructions() (string, error) {
	return traceWithReturnError(func() (string, error) {
		view, err := self.current()
		if err != nil {
			return "", err
		}
		return view.Instructions()
	})
}

// Write only after confirmation against this vault's displayed text.
func (self *SidecarHarnessPreferences) SetInstructions(vault, before, text string, confirmed bool) error {
	return traceWithError(func() error {
		view, err := self.current()
		if err != nil {
			return err
		}
		return view.SetInstructions(vault, before, text, confirmed)
	})
}

// Save the displayed time limits and first-pass notification preference.
func (self *SidecarHarnessPreferences) SetDeadlineDefaults(vault, beforeJson, nextJson string, confirmed bool) error {
	return traceWithError(func() error {
		view, err := self.current()
		if err != nil {
			return err
		}
		return view.SetDeadlineDefaults(vault, beforeJson, nextJson, confirmed)
	})
}

// Save the displayed hedging and busy-session choices.
func (self *SidecarHarnessPreferences) SetParallelDefaults(vault, beforeJson, nextJson string, confirmed bool) error {
	return traceWithError(func() error {
		view, err := self.current()
		if err != nil {
			return err
		}
		return view.SetParallelDefaults(vault, beforeJson, nextJson, confirmed)
	})
}

// Read the selected member's versioned memory settings.
func (self *SidecarHarnessPreferences) Memory() (string, error) {
	return traceWithReturnError(func() (string, error) {
		view, err := self.current()
		if err != nil {
			return "", err
		}
		return view.Memory()
	})
}

// Apply a confirmed memory edit or undo against the displayed version.
func (self *SidecarHarnessPreferences) EditMemory(editJson string, confirmed bool) (string, error) {
	return traceWithReturnError(func() (string, error) {
		view, err := self.current()
		if err != nil {
			return "", err
		}
		return view.EditMemory(editJson, confirmed)
	})
}

// Read the selected member's default mentor and named agent exceptions.
func (self *SidecarHarnessPreferences) Mentors() (string, error) {
	return traceWithReturnError(func() (string, error) {
		view, err := self.current()
		if err != nil {
			return "", err
		}
		return view.Mentors()
	})
}

// A confirmed empty-agent choice changes the default. Only a named
// exception may carry the person's separate disclosure acknowledgment.
func (self *SidecarHarnessPreferences) SetMentor(agent string, model string, acknowledged bool, confirmed bool) error {
	return traceWithError(func() error {
		view, err := self.current()
		if err != nil {
			return err
		}
		return view.SetMentor(agent, model, acknowledged, confirmed)
	})
}
