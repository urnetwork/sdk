// Functions whose names have a path, type arguments and calls that Go inlines, for the names and lines that packwasm
// shortens and finds again.
package named

import (
	"cmp"
	"slices"
)

type Value struct {
	Number int
}

// Get has a value receiver, so Go makes a function of its own for a pointer, which panics for nil.
func (self Value) Get() int {
	return self.Number
}

// At is compiled once for each kind of T, all with one printed name.
//
//go:noinline
func At[T any](values []T, index int) T {
	return valueAt(values, index)
}

// Go inlines it.
func valueAt[T any](values []T, index int) T {
	return values[index]
}

// Sorted sorts with a function that Go compiles for the type.
func Sorted[T cmp.Ordered](values []T) []T {
	slices.SortFunc(values, func(a T, b T) int { return cmp.Compare(a, b) })
	return values
}

// Run calls in a goroutine of its own.
func Run(call func()) {
	go func() {
		call()
	}()
}
