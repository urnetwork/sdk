//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_program_run_place.go -- where a new run of a program starts: on this device,
// or in one of the person's own enclaves that answers now (DESIGN-COMPUTE §29.12). A
// run in an enclave is asked for once, by the enclave's name, and the core there reads
// the program again from the person's own vault.

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

// One place a run can start in. Immutable.
type SidecarProgramRunPlace struct {
	// for PickPlace, "" for this device
	Key string `json:"key"`
	// a person's text, "" for this device
	Name string `json:"name"`
	// the device in hand, in a browser the browser
	This bool `json:"this"`
}

type SidecarProgramRunPlaceList struct {
	exportedList[*SidecarProgramRunPlace]
}

func NewSidecarProgramRunPlaceList() *SidecarProgramRunPlaceList {
	return &SidecarProgramRunPlaceList{
		exportedList: *newExportedList[*SidecarProgramRunPlace](),
	}
}

// The enclaves among the harnesses that a run can be asked for now, in their order. An
// enclave that answers, whose tier is on, and that no import has for itself, by the
// names of the person's imports: the core refuses one of those under another name.
func sidecarProgramRunPlaces(harnesses []*SidecarHarnessRow, imports []string) []*SidecarProgramRunPlace {
	places := []*SidecarProgramRunPlace{}
	for _, harness := range harnesses {
		name, isEnclave := strings.CutPrefix(harness.Key, SidecarHarnessEnclave+":")
		if !isEnclave || harness.Kind != SidecarHarnessEnclave || harness.TierOff || harness.DeniedBy != "" || !sidecar.ValidProgramEnclaveTarget(name) ||
			harness.Status != SidecarHarnessReady && harness.Status != SidecarHarnessWorking || slices.Contains(imports, name) {
			continue
		}
		places = append(places, &SidecarProgramRunPlace{Key: name, Name: sidecarSessionLine(name)})
	}
	return places
}

// The names of the person's imports in the core's program list.
func sidecarProgramImportNames(encoded []byte) []string {
	names := []string{}
	list := newSidecarJsonObject(encoded)
	for _, section := range []string{"running", "scheduled", "favorites", "recent", "all"} {
		for _, row := range list.objects(section) {
			if kind, _ := row.text("kind"); kind == string(sidecar.ProgramKindImport) {
				if name, _ := row.text("name"); name != "" && !slices.Contains(names, name) {
					names = append(names, name)
				}
			}
		}
	}
	return names
}

// See sidecarProgramSource.
func (self *sidecarProgramCoreSource) places(ctx context.Context) ([]*SidecarProgramRunPlace, error) {
	answer, err := newSidecarHarnessesSource(self.owner, self.sidecarViewMember).list(ctx)
	if err != nil {
		return nil, err
	}
	if answer.refused {
		return nil, nil
	}
	encoded, err := self.programs.listWithCtx(ctx, "")
	if err != nil {
		return nil, sidecarProgramsReadError(err)
	}
	return sidecarProgramRunPlaces(answer.rows, sidecarProgramImportNames([]byte(encoded))), nil
}

// The inputs of a run in place, as SidecarPrograms.Run takes them.
func sidecarProgramRunRequest(inputs map[string]string, place string) (string, error) {
	if place == "" {
		encoded, err := json.Marshal(inputs)
		return string(encoded), err
	}
	encoded, err := json.Marshal(struct {
		Enclave string            `json:"enclave"`
		Inputs  map[string]string `json:"inputs"`
	}{Enclave: place, Inputs: inputs})
	return string(encoded), err
}

// Where the run of the form starts: one of the places shown, "" for this device. A run
// in an enclave has the program's own deadline.
func (self *SidecarProgramViewController) PickPlace(key string) {
	self.do(func() {
		state := self.current()
		if !self.canAct() || state.sheet != SidecarProgramSheetRun || key != "" && !slices.ContainsFunc(state.places, func(place *SidecarProgramRunPlace) bool { return place.Key == key }) {
			return
		}
		self.tierWaits.drop()
		self.change(func(state *sidecarProgramState) {
			state.placeKey = key
			if key != "" {
				state.due, state.dueFits = time.Time{}, false
			}
			state.forgetRefusal()
		})
	})
}

// Reads the places as the form opens. One that can't be read is no reason to say
// anything: the run starts here, as it does without an enclave.
func (self *SidecarProgramViewController) askPlaces() {
	self.placeAsks.drop()
	if self.page.Row.Kind == SidecarProgramKindTemplate {
		// its schedule names where it runs
		return
	}
	sidecarViewAsk(self.sidecarView, &self.placeAsks, self.source.places, func(places []*SidecarProgramRunPlace, err error) {
		if err != nil || self.current().sheet != SidecarProgramSheetRun {
			return
		}
		self.change(func(state *sidecarProgramState) {
			state.places = places
			if !slices.ContainsFunc(places, func(place *SidecarProgramRunPlace) bool { return place.Key == state.placeKey }) {
				state.placeKey = ""
			}
		})
	})
}

// The places of the form, this device first, none where there is no choice.
func (self *sidecarProgramState) shownPlaces() *SidecarProgramRunPlaceList {
	list := NewSidecarProgramRunPlaceList()
	if len(self.places) != 0 {
		list.Add(&SidecarProgramRunPlace{This: true})
		list.addAll(self.places...)
	}
	return list
}

// What a refusal named was changed, so it is said no more.
func (self *sidecarProgramState) forgetRefusal() {
	if self.refusal != nil {
		self.refusal, self.failed, self.failedKey, self.failedReason = nil, "", "", ""
	}
}
