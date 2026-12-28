package sdk

import (
	"encoding/json"
	"reflect"
	"slices"
)

// use a exported lists since arrays of structs are not exportable
// (see notes in `client.go`)

// conforms to `json.Marshaler` and `json.Unmarshaler`
type exportedList[T any] struct {
	values []T
}

func newExportedList[T any]() *exportedList[T] {
	return &exportedList[T]{}
}

func (self *exportedList[T]) Len() int {
	return len(self.values)
}

func (self *exportedList[T]) Get(i int) T {
	return self.values[i]
}

func (self *exportedList[T]) Add(value T) {
	self.values = append(self.values, value)
}

func (self *exportedList[T]) addAll(values ...T) {
	self.values = append(self.values, values...)
}

func (self *exportedList[T]) getAll() []T {
	return slices.Clone(self.values)
}

func (self *exportedList[T]) Contains(v T) bool {
	for _, value := range self.values {
		if reflect.DeepEqual(value, v) {
			return true
		}
	}
	return false
}

func (self *exportedList[T]) UnmarshalJSON(b []byte) error {
	return json.Unmarshal(b, &self.values)
}

// An empty list marshals as `[]`, not as `null`.
//
// `json.Marshal` renders a nil slice as the document `null`, and every one of
// these lists starts out with a nil `values`. That is valid json and it is
// what Go always does, but it makes an empty list indistinguishable from an
// absent one for consumers that unwrap the document into a typed container:
// the generated c++ wrapper's `parseJson<T>` fed `null` threw
// `type_error.302` out of every list getter at session start, because at that
// moment every list is empty. A list type that cannot render "empty" is the
// root cause; the wrapper also guards `null` now, but this is the fix that
// makes the wire correct rather than merely survivable.
func (self *exportedList[T]) MarshalJSON() ([]byte, error) {
	if self.values == nil {
		return []byte("[]"), nil
	}
	return json.Marshal(self.values)
}

type StringList struct {
	exportedList[string]
}

func NewStringList() *StringList {
	return &StringList{
		exportedList: *newExportedList[string](),
	}
}

// A list of a core's strings, never nil.
func sidecarStringListOf(values []string) *StringList {
	list := NewStringList()
	list.addAll(values...)
	return list
}

func (self *StringList) Contains(v string) bool {
	return slices.Contains(self.values, v)
}

type Int64List struct {
	exportedList[int64]
}

func NewInt64List() *Int64List {
	return &Int64List{
		exportedList: *newExportedList[int64](),
	}
}

func (self *Int64List) Contains(v int64) bool {
	return slices.Contains(self.values, v)
}

type IntList struct {
	exportedList[int]
}

func NewIntList() *IntList {
	return &IntList{
		exportedList: *newExportedList[int](),
	}
}

func (self *IntList) Contains(v int) bool {
	return slices.Contains(self.values, v)
}
