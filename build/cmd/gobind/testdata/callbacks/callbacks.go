// Package callbacks is the smallest binding with a callback from Go into Java,
// for the tests of sdk/build/cmd/gobind.
package callbacks

// Called by Go, implemented in Java.
type Callback interface {
	Result()
}
