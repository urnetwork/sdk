package sdk

import (
	"reflect"
	"testing"
)

// Fields and methods that were removed because nothing used them or nothing
// answered them. A new one should not take an old name with another meaning.
func TestRemovedMembersStayRemoved(t *testing.T) {
	for _, removed := range []struct {
		value   any
		fields  []string
		methods []string
	}{
		// a diagnostic of a recovery rule that connect no longer has
		{value: &DeviceLocal{}, methods: []string{"SetTransferDiagLaneRule", "TransferDiagLaneRule"}},
		// a provider's extra send permission, which nothing turned on
		{value: &DeviceLocalSettings{}, fields: []string{"ProviderSendBorrowByteCount"}},
		// a provider that provides nothing always runs one carrier
		{value: &DeviceLocalSettings{}, fields: []string{"ProviderFamilyTransportsWhileNotProviding"}},
	} {
		pointerType := reflect.TypeOf(removed.value)
		for _, name := range removed.fields {
			if _, ok := pointerType.Elem().FieldByName(name); ok {
				t.Errorf("%s has the field %s again", pointerType.Elem().Name(), name)
			}
		}
		for _, name := range removed.methods {
			if _, ok := pointerType.MethodByName(name); ok {
				t.Errorf("%s has the method %s again", pointerType.Elem().Name(), name)
			}
		}
	}
}
