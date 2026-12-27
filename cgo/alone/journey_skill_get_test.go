//go:build sidecar_alone

package alone

// journey_skill_get_test.go -- somebody else's skill (T54 to T59; COMPUTE 43): got from the release's list and from a link, used,
// updated and removed.
//
// A skill runs in a cloud computer of its own, which nobody provides yet: every app and ur say "This isn't available yet." where
// its review would stand (D-UI-131), and the release lists no skill until its reviews are in. These journeys are red until then.

import (
	"strings"
	"testing"
)

const bakersAdvice = "Bake it at 180 degrees."

// The person's own import of the skill at link, with their yes to its computer.
func (self *App) getSkill(name string, link string) {
	self.t.Helper()
	taken := self.ReviewSkillAt(name, link)
	self.world.computersDo(self.t, self.NetworkId, computerRuns)
	taken.Send()
	self.Approve("enclave_create", name)
	taken.Close()
	self.AwaitSkill(name)
}

// T54, T55, T56, T59, kind 19: nothing of a skill runs before the person has read it whole. The no makes no computer, the yes one, and
// their agent there knows what the skill says.
func TestJourneyGetsASkill(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bar := app.startComputers()
		defer bar.Close()

		// the release's own first, so that a list with nothing in it is said and the link is still tried
		skills := app.ReleaseSkills()
		if len(skills) == 0 {
			t.Errorf("%s lists no skill of the release", app.Name)
		}

		name := newSkillName()
		link := app.world.putSkill(t, name, bakersAdvice)
		refused := app.ReviewSkillAt(name, link)
		if !strings.Contains(refused.shown, "MIT") || !strings.Contains(refused.shown, "cakes.example") {
			t.Errorf("%s doesn't say whose the skill is and by which licence: %s", app.Name, refused.shown)
		}
		refused.Send()
		app.Refuse("enclave_create", name)
		refused.Close()
		if sold := app.world.computers(t, app.NetworkId); len(sold) != 0 {
			t.Fatalf("%s asked for a computer that its person refused: %+v", app.Name, sold)
		}
		if state := app.SkillState(name); state == "ready" || state == "running" {
			t.Fatalf("%s runs a skill that its person refused: %s", app.Name, state)
		}

		app.getSkill(name, link)
		if len(skills) != 0 {
			got := app.ReviewReleaseSkill(skills[0])
			got.Send()
			app.Approve("enclave_create", skills[0])
			got.Close()
			app.AwaitSkill(skills[0])
		}
	})
}

// T57, T58, kinds 19 and 22: what the author changed is shown before it is taken, the one that runs stays until then, and a removed
// one is gone with its computer.
func TestJourneyUpdatesAndRemovesASkill(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bar := app.startComputers()
		defer bar.Close()
		name := newSkillName()
		app.getSkill(name, app.world.putSkill(t, name, bakersAdvice))

		app.world.putSkill(t, name, "Bake it at 200 degrees.")
		app.DoWithSkill(name, "update", "SKILL.md")
		app.Approve("enclave_create", name)
		app.AwaitSkill(name)

		app.DoWithSkill(name, "remove")
		app.Refuse("enclave_delete")
		if state := app.SkillState(name); state == "" {
			t.Fatalf("%s removed a skill whose person said no", app.Name)
		}
		app.DoWithSkill(name, "remove")
		app.Approve("enclave_delete")
		app.Until("without the skill "+name, func() bool { return app.SkillState(name) == "" })
		app.UntilWithin(computerStartWait, "rid of the skill's computers at the seller", func() bool {
			for _, sold := range app.world.computers(t, app.NetworkId) {
				if !sold.Deleted {
					return false
				}
			}
			return true
		})
	})
}
