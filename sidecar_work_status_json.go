//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_work_status_json.go -- reads the core's JSON for the screens of
// programs and agents, field by field. A field that is missing, or of another
// type than the core writes, is absent: never zero, never a failure of the
// whole answer. A screen then says it is unavailable.

import (
	"encoding/json"
	"math"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/urnetwork/connect"
)

// One object of the core's JSON, nil for none.
type sidecarJsonObject map[string]json.RawMessage

func newSidecarJsonObject(encoded []byte) sidecarJsonObject {
	var object sidecarJsonObject
	if json.Unmarshal(encoded, &object) != nil {
		return nil
	}
	return object
}

// Sets a field to a text. For an object of the caller's own.
func (self sidecarJsonObject) setText(name string, value string) {
	// a string has no way not to encode
	self[name], _ = json.Marshal(value)
}

func (self sidecarJsonObject) encode() []byte {
	// each field was read from JSON, so it is JSON
	encoded, _ := json.Marshal(self)
	return encoded
}

// Whether the object says the field is null, which is a fact; a field left out
// is not one.
func (self sidecarJsonObject) null(name string) bool {
	return string(self[name]) == "null"
}

// Whether the object has a value for the field.
func (self sidecarJsonObject) has(name string) bool {
	return 0 < len(self[name]) && !self.null(name)
}

func (self sidecarJsonObject) text(name string) (value string, ok bool) {
	if self.null(name) {
		return "", false
	}
	ok = json.Unmarshal(self[name], &value) == nil
	return
}

// A whole number.
func (self sidecarJsonObject) integer(name string) (value int64, ok bool) {
	if self.null(name) {
		return 0, false
	}
	ok = json.Unmarshal(self[name], &value) == nil
	return
}

// A whole number of at least 0.
func (self sidecarJsonObject) count(name string) (int64, bool) {
	value, ok := self.integer(name)
	if !ok || value < 0 {
		return 0, false
	}
	return value, true
}

// A whole number of at least 0, or none, which reads as 0; false for any other.
func (self sidecarJsonObject) countOrNone(name string) (int64, bool) {
	if !self.has(name) {
		return 0, true
	}
	return self.count(name)
}

func (self sidecarJsonObject) number(name string) (value float64, ok bool) {
	if self.null(name) || json.Unmarshal(self[name], &value) != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, false
	}
	return value, true
}

func (self sidecarJsonObject) flag(name string) bool {
	var value bool
	return json.Unmarshal(self[name], &value) == nil && value
}

func (self sidecarJsonObject) object(name string) sidecarJsonObject {
	return newSidecarJsonObject(self[name])
}

func (self sidecarJsonObject) objects(name string) []sidecarJsonObject {
	var encoded []json.RawMessage
	if json.Unmarshal(self[name], &encoded) != nil {
		return nil
	}
	objects := []sidecarJsonObject{}
	for _, one := range encoded {
		if object := newSidecarJsonObject(one); object != nil {
			objects = append(objects, object)
		}
	}
	return objects
}

// The objects of a field that is a list of them, false when anything else is in
// it: for what a person decides on, where one entry less is another question.
func (self sidecarJsonObject) wholeObjects(name string) ([]sidecarJsonObject, bool) {
	if len(self[name]) == 0 || self.null(name) {
		return nil, true
	}
	var encoded []json.RawMessage
	if json.Unmarshal(self[name], &encoded) != nil {
		return nil, false
	}
	objects := self.objects(name)
	return objects, len(objects) == len(encoded)
}

// An id in its canonical spelling, never the zero one.
func (self sidecarJsonObject) id(name string) (string, bool) {
	value, ok := self.text(name)
	if !ok {
		return "", false
	}
	id, err := connect.ParseId(value)
	if err != nil || id == (connect.Id{}) || id.String() != value {
		return "", false
	}
	return value, true
}

// A time in unix milliseconds. The zero time, which the core writes for none,
// is none.
func (self sidecarJsonObject) millis(name string) (int64, bool) {
	value, ok := self.text(name)
	if !ok {
		return 0, false
	}
	at, err := time.Parse(time.RFC3339Nano, value)
	if err != nil || at.UnixMilli() <= 0 {
		return 0, false
	}
	return at.UnixMilli(), true
}

// How many characters of a text a person can't see where they are: a model reads
// them, so whoever reviews its instructions is told. The joiners inside emoji
// and scripts are not counted.
func sidecarHiddenCount(text string) int {
	count := 0
	for _, r := range text {
		switch {
		case r == '\n' || r == '\r' || r == '\t' || r == '\u200c' || r == '\u200d':
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r), unicode.Is(unicode.Co, r):
			count += 1
		}
	}
	return count
}

// A name that goes back to the core as it was shown, "" when nothing of it shows
// or it would show as another.
func (self sidecarJsonObject) exactText(name string) string {
	value, _ := self.text(name)
	if strings.TrimSpace(value) == "" || sidecarShownText(value) != value {
		return ""
	}
	return value
}

// The text of one line, "" when nothing of it shows.
func (self sidecarJsonObject) shownText(name string) string {
	value, _ := self.text(name)
	return strings.TrimSpace(sidecarShownText(value))
}

// The lines of a field that is a list of texts.
func (self sidecarJsonObject) shownLines(name string) []string {
	var lines []string
	if json.Unmarshal(self[name], &lines) != nil {
		return nil
	}
	for i, line := range lines {
		lines[i] = sidecarShownText(line)
	}
	return lines
}

// Whether a field is a list of texts, or has none.
func (self sidecarJsonObject) linesFit(name string) bool {
	if len(self[name]) == 0 || self.null(name) {
		return true
	}
	// a null in the list would read as an empty line
	var lines []*string
	return json.Unmarshal(self[name], &lines) == nil && !slices.Contains(lines, nil)
}

// Whether the object has no field but these.
func (self sidecarJsonObject) within(names ...string) bool {
	for name := range self {
		if !slices.Contains(names, name) {
			return false
		}
	}
	return true
}

// Whether the object has these fields and no other.
func (self sidecarJsonObject) only(names ...string) bool {
	return len(self) == len(names) && self.within(names...)
}
