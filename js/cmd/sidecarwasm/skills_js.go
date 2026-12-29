//go:build js && wasm && sidecar_page

package main

// What a page's agents find skills with, and their shell (DESIGN-COMPUTE.md §60.4 and §61.7). A page keeps no library, so
// skill_find searches the person's own skills and ours. The shell runs a script inside this program, and starts none.

import (
	"github.com/urnetwork/sidecar"
	// the shell of the Harness, which its import gives the core
	_ "github.com/urnetwork/sidecar/scriptevs"
	"github.com/urnetwork/sidecar/skillhub"
	"github.com/urnetwork/sidecar/skillpack"
)

func setPageSkills(local *sidecar.Sidecar) error {
	skills, err := local.Skills()
	if err != nil {
		return err
	}
	skills.SetHost(skillhub.NewTextHost(skillpack.DefaultSettings()))
	return nil
}
