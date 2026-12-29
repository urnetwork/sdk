//go:build !ios_extension && !js

package sdk

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
	"gopkg.in/yaml.v3"
)

const (
	testGpuDriverText = "The graphics driver on the machines of Chutes has a known security hole. Until Chutes updates it, another customer on the same machine could use the hole to read your text."
	testGpuSharedText = "Other customers may use other graphics cards in the same machine."
)

// What is true of the GPUs of Chutes' machines stands beside the holder in the two texts that every app draws: the model's
// in the picker, and its answer's. Nothing is added where there is nothing to say.
func TestSidecarModelSaysWhatIsTrueOfItsGpus(t *testing.T) {
	state := &sidecarModelPickerState{}
	noted := sidecar.AttestGpuNotes(&protocol.AttestationResult{Provider: "chutes", GpuDriverUnrepaired: true})
	for _, test := range []struct {
		notes []sidecar.AttestGpuNote
		want  string
	}{
		{want: "AP · anonymous holder"},
		{notes: noted, want: "AP · anonymous holder · " + testGpuDriverText},
		{notes: append(slices.Clone(noted), sidecar.AttestGpuNote{Key: sidecar.AttestGpuNoteKeyShared, Text: testGpuSharedText}), want: "AP · anonymous holder · " + testGpuDriverText + " " + testGpuSharedText},
	} {
		entry := testModelRow(testModelEntry("chutes-m", "tee", "AP", func(entry *sidecar.InferModelsEntry) {
			entry.HolderLine, entry.GpuNotes = "AP · anonymous holder", test.notes
		}))
		row := state.row(testModelPicker("chat", entry), entry, time.Now())
		connect.AssertEqual(t, row.Holder, test.want)
	}
	// a mentor's machines count, and the sentence that both would give is there once
	pair := testModelRow(testModelEntry("local", "local", "local"), func(row *sidecar.InferPickerRow) {
		row.Mentor = testModelEntry("chutes-m", "tee", "AP", func(entry *sidecar.InferModelsEntry) { entry.GpuNotes = noted })
	})
	connect.AssertEqual(t, state.row(testModelPicker("chat", pair), pair, time.Now()).Holder, testGpuDriverText)
	before := sidecarModelRevision(pair)
	pair.Worker.GpuNotes = noted
	connect.AssertEqual(t, state.row(testModelPicker("chat", pair), pair, time.Now()).Holder, testGpuDriverText)
	if before == sidecarModelRevision(pair) {
		t.Error("a pick confirmed without the sentence still stands with it")
	}

	live := foldSidecarThread(
		`{"type":"attestation","model":"m","label":"AP","tier":"light","provider":"chutes","holder":"Example Hosting","result":{"provider":"chutes","gpuDriverUnrepaired":true,"gpuTopology":"ppcie"}}`,
		`{"type":"message_end","message":{"role":"assistant","model":"m","content":[{"type":"text","text":"one"}]}}`,
		`{"type":"message_start","message":{"role":"assistant","content":[]}}`,
		`{"type":"attestation","model":"m","label":"AP","tier":"light","provider":"chutes","result":{"provider":"chutes","gpuTopology":"single"}}`,
		`{"type":"message_end","message":{"role":"assistant","model":"m","content":[{"type":"text","text":"two"}]}}`,
	)
	rows := sidecarThreadRowsOf(live, SidecarThreadStatus)
	connect.AssertEqual(t, []string{rows[0].Status.HolderText, rows[1].Status.HolderText},
		[]string{"Example Hosting · " + testGpuDriverText + " This machine’s GPUs talk to each other unencrypted.", ""})
}

// The core's sentences are the English of the keys that they name. It reads the store that
// URNETWORK_LOCALIZATIONS_KEYS_DIR names.
func TestSidecarModelGpuNoteKeysMatchTheStore(t *testing.T) {
	keysDir := os.Getenv("URNETWORK_LOCALIZATIONS_KEYS_DIR")
	if keysDir == "" {
		t.Skip("URNETWORK_LOCALIZATIONS_KEYS_DIR is not set, so there is no store to compare with")
	}
	notes := sidecar.AttestGpuNotes(&protocol.AttestationResult{Provider: "chutes", GpuDriverUnrepaired: true, GpuTopology: "ppcie"})
	connect.AssertEqual(t, len(notes), 2)
	notes = append(notes, sidecar.AttestGpuNote{Key: sidecar.AttestGpuNoteKeyShared, Text: testGpuSharedText})
	for _, note := range notes {
		data, err := os.ReadFile(filepath.Join(keysDir, note.Key+".yaml"))
		if err != nil {
			t.Errorf("the store has no key %q", note.Key)
			continue
		}
		key := struct {
			Localizations map[string]string `yaml:"localizations"`
		}{}
		if err := yaml.Unmarshal(data, &key); err != nil {
			t.Fatalf("%s: %v", note.Key, err)
		}
		connect.AssertEqual(t, strings.ReplaceAll(key.Localizations["en"], "{provider}", note.Provider), note.Text)
	}
}
