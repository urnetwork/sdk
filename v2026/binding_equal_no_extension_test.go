//go:build !ios_extension

// The tests of binding_equal_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of binding_equal_test.go
// builds there.
package sdk

import (
	"testing"
)

// Two lists of a type are equal through the binding whatever they hold: the
// reason a snapshot that holds lists carries its version.
func TestBindingEqualTakesAnyTwoListsOfATypeForEqual(t *testing.T) {
	waiting := NewAdvancedSpeedRowList()
	waiting.Add(&AdvancedSpeedRow{ClientId: NewId(), State: ProviderSpeedStateWaiting})
	measured := NewAdvancedSpeedRowList()
	measured.Add(&AdvancedSpeedRow{ClientId: NewId(), State: ProviderSpeedStateDone, HasLatency: true, LatencyMillis: 42})
	measured.Add(&AdvancedSpeedRow{ClientId: NewId(), State: ProviderSpeedStateWaiting})
	if !bindingEqual(t, waiting, measured) {
		t.Fatal("the binding tells two lists apart")
	}
	if !bindingEqual(t, NewAdvancedSummaryItemList(), &AdvancedSummaryItemList{}) {
		t.Fatal("the binding tells two empty lists apart")
	}
}

// A value field, and a bound struct's own fields, tell two values apart.
func TestBindingEqualComparesEachExportedField(t *testing.T) {
	snapshot := func() *AdvancedSettingsSnapshot {
		return &AdvancedSettingsSnapshot{
			Loaded:        true,
			MinProviders:  2,
			MaxProviders:  4,
			FixedIpBackup: &ConnectLocation{Name: "Somewhere"},
			SpeedRows:     NewAdvancedSpeedRowList(),
		}
	}
	if !bindingEqual(t, snapshot(), snapshot()) {
		t.Fatal("the binding tells two equal snapshots apart")
	}
	moreProviders := snapshot()
	moreProviders.MaxProviders = 5
	if bindingEqual(t, snapshot(), moreProviders) {
		t.Fatal("the binding misses a value field")
	}
	otherBackup := snapshot()
	otherBackup.FixedIpBackup.Name = "Elsewhere"
	if bindingEqual(t, snapshot(), otherBackup) {
		t.Fatal("the binding misses a bound struct's field")
	}
	noBackup := snapshot()
	noBackup.FixedIpBackup = nil
	if bindingEqual(t, snapshot(), noBackup) {
		t.Fatal("the binding takes a nil struct for one")
	}
	if bindingEqual(t, NewId(), NewId()) {
		t.Fatal("the binding misses an id's string")
	}
}
