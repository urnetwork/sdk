//go:build sidecar_alone

package alone

// world_tuning_test.go -- what the private model (world_model_test.go) says to the tasks of a tuning. They are the release's
// own (sidecar/bench/tuning), so the talks are told apart by the tasks' words and not by a journey's.

import (
	"regexp"
	"testing"

	"github.com/urnetwork/sidecar/bench"
)

// Words that a request carries as the task has them, whatever JSON does with the rest.
var plainWords = regexp.MustCompile(`[A-Za-z0-9 ,.]+`)

// The model answers each task runCount times with words alone, which solve none.
func (self *World) scriptTuning(t *testing.T, runCount int) {
	t.Helper()
	set, err := bench.Tuning()
	if err != nil {
		t.Fatal(err)
	}
	turns := []turn{}
	for range runCount {
		turns = append(turns, turn{Text: "I can't tell from these files."})
	}
	choosing, judging := set.Split()
	for _, task := range append(append([]*bench.Task{}, choosing...), judging...) {
		longest := ""
		for _, words := range plainWords.FindAllString(task.Prompt, -1) {
			if len(longest) < len(words) {
				longest = words
			}
		}
		self.script(t, longest, turns...)
	}
}
