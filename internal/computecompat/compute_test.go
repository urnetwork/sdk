//go:build !ios_extension && !sidecar_http && !js

package computecompat

import "testing"

// A change request must be rejected without calling either read.
type testNoRead struct {
	reads int
}

func (self *testNoRead) Tiers() (string, error) {
	self.reads++
	return "", nil
}

func (self *testNoRead) Balance() (string, error) {
	self.reads++
	return "", nil
}

func TestLegacyComputeChangeCannotTriggerAPayment(t *testing.T) {
	reader := &testNoRead{}
	for _, body := range []string{
		`{}`, `{"mode":"monthly"}`, `{"mode":"monthly","on":true}`, `{"mode":"threshold","on":null}`,
		`{"mode":"threshold","on":true,"on":false}`, `{"mode":"threshold","mode":"monthly","on":false}`,
		`{"mode":"monthly","on":false,"credits":5}`, `{"mode":"threshold","on":false}{}`,
		`{"mode":"paygo","on":false}`, `{"mode":"threshold","on":"false"}`,
	} {
		if err := AlreadyOff(reader, body); err == nil || reader.reads != 0 {
			t.Fatalf("accepted or read for %s", body)
		}
	}
}
