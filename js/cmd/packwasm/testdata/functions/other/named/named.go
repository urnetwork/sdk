// A package with the name of another, so that a function of one has the short name of the other's.
package named

// Sorted is the other package's too.
//
//go:noinline
func Sorted(values []int) int {
	return len(values)
}

// Only is in this one alone.
//
//go:noinline
func Only(values []int) int {
	return cap(values)
}
