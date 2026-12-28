package sdk

// binding_equal_test.go -- what a binding's generated equals takes for equal,
// for the tests of a snapshot an app keeps as a value.

import (
	"reflect"
	"testing"
)

// Whether a binding takes two values of a bound type for equal, as gomobile's
// generated Java equals does (golang.org/x/mobile bind/genjava.go,
// genObjectMethods). Android's Compose state and Kotlin's state flows keep the
// value they hold when the next one is equal to it. The equals compares the
// exported fields alone, a value by its value and a bound struct by its own
// equals; a list has no exported field (exportedList), so any two lists of a
// type are equal there, whatever they hold.
func bindingEqual(t *testing.T, a any, b any) bool {
	t.Helper()
	return bindingEqualValues(t, reflect.ValueOf(a), reflect.ValueOf(b))
}

func bindingEqualValues(t *testing.T, a reflect.Value, b reflect.Value) bool {
	t.Helper()
	switch a.Kind() {
	case reflect.Pointer:
		if a.IsNil() || b.IsNil() {
			return a.IsNil() == b.IsNil()
		}
		return bindingEqualValues(t, a.Elem(), b.Elem())
	case reflect.Struct:
		for i := 0; i < a.NumField(); i += 1 {
			if !a.Type().Field(i).IsExported() {
				continue
			}
			if !bindingEqualValues(t, a.Field(i), b.Field(i)) {
				return false
			}
		}
		return true
	case reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Float32, reflect.Float64, reflect.String:
		return a.Equal(b)
	default:
		t.Fatalf("bindingEqual: a field of kind %s, which this does not model", a.Kind())
		return false
	}
}
