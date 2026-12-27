//go:build cgo

// The real error-id exports: the sdk's verdict passes through, and every call
// that cannot run answers the internal id rather than NULL.
package main

import (
	"reflect"
	"testing"
	"unsafe"

	"github.com/urnetwork/sdk/v2026"
)

// An export whose result is an error id answers "" when the call succeeded,
// so it can never answer NULL: the c++ wrapper takes NULL as "", and the apps
// read "" as saved or valid. A call that could not run answers
// URNET_ERROR_ID_INTERNAL. The id is written out here because it is abi: the
// apps mirror the literal (gen/gen.go errorIdInternal).
const testingErrorIdInternal = "internal_error"

// Calls an error-id export with callExportNil's arguments and reads its
// answer.
func errorIdAnswer(t *testing.T, fn any, args ...any) string {
	t.Helper()
	answer := callExportNil(t, fn, args...)[0]
	if answer.IsNil() {
		t.Fatal("the export answered NULL, which the c++ wrapper reads as \"\", success")
	}
	text := goStringAt(answer.UnsafePointer())
	callExportNil(t, urnet_free_string, answer.UnsafePointer())
	return text
}

// Calls an export through reflect, converting each argument to the parameter's
// own type. A nil argument is that type's zero value, which is how a NULL
// out_error or a NULL char* is passed from here, and an unsafe.Pointer argument
// becomes a typed pointer at that address through reflect.NewAt, which is how a
// char* an export handed back is passed to another export without naming
// C.char. It and goStringAt were declared beside the messaging ABI's tests,
// which moved to github.com/urnetwork/message.
func callExportNil(t *testing.T, fn any, args ...any) []reflect.Value {
	t.Helper()
	value := reflect.ValueOf(fn)
	shape := value.Type()
	if shape.NumIn() != len(args) {
		t.Fatalf("the export takes %d arguments and %d were passed", shape.NumIn(), len(args))
	}
	in := make([]reflect.Value, 0, len(args))
	for at, arg := range args {
		if arg == nil {
			in = append(in, reflect.Zero(shape.In(at)))
			continue
		}
		if p, isPointer := arg.(unsafe.Pointer); isPointer {
			in = append(in, reflect.NewAt(shape.In(at).Elem(), p))
			continue
		}
		in = append(in, reflect.ValueOf(arg).Convert(shape.In(at)))
	}
	return value.Call(in)
}

// Reads a NUL-terminated C string an export handed back, without naming a C
// type.
func goStringAt(p unsafe.Pointer) string {
	if p == nil {
		return ""
	}
	out := []byte{}
	for at := uintptr(0); ; at += 1 {
		c := *(*byte)(unsafe.Pointer(uintptr(p) + at))
		if c == 0 {
			break
		}
		out = append(out, c)
	}
	return string(out)
}

// The check of one url answers the sdk's own verdict: "" for a url the space
// can query and the refusal's id otherwise.
func TestErrorIdExportAnswersTheSdkVerdict(t *testing.T) {
	for _, row := range []struct {
		dohUrl  string
		errorId string
	}{
		{dohUrl: "https://192.0.2.53/dns-query", errorId: ""},
		{dohUrl: "http://192.0.2.53/dns-query", errorId: sdk.ControlDohErrorHttpsRequired},
	} {
		dohUrl := cString(row.dohUrl)
		got := errorIdAnswer(t, urnet_validate_control_doh_url, dohUrl)
		cStringFree(dohUrl)
		if got != row.errorId {
			t.Errorf("%s answered %q, want %q", row.dohUrl, got, row.errorId)
		}
	}
}

// Settings json that does not decode is never checked, so it must not read
// as settings that validate.
func TestErrorIdExportAnswersInternalErrorForJsonThatDoesNotDecode(t *testing.T) {
	settings := cString(`{"enabled": true, "port": "443"`)
	defer cStringFree(settings)
	if got := errorIdAnswer(t, urnet_validate_vless_settings, settings); got != testingErrorIdInternal {
		t.Errorf("validate_vless_settings answered %q for json that does not decode", got)
	}

	space := newHandle(&sdk.NetworkSpace{})
	defer handleRelease(space)
	if got := errorIdAnswer(t, urnet_network_space_set_vless_settings, space, settings); got != testingErrorIdInternal {
		t.Errorf("set_vless_settings answered %q for json that does not decode", got)
	}
	dohUrls := cString(`["https://192.0.2.53/dns-query"`)
	defer cStringFree(dohUrls)
	if got := errorIdAnswer(t, urnet_network_space_set_control_doh_urls, space, dohUrls); got != testingErrorIdInternal {
		t.Errorf("set_control_doh_urls answered %q for json that does not decode", got)
	}
}

// A space handle that does not resolve saves nothing: the null handle, and one
// that was never issued.
func TestErrorIdExportAnswersInternalErrorForAHandleThatDoesNotResolve(t *testing.T) {
	const unknown = uint64(1) << 62
	for _, space := range []uint64{0, unknown} {
		if got := errorIdAnswer(t, urnet_network_space_set_vless_settings, space, nil); got != testingErrorIdInternal {
			t.Errorf("set_vless_settings on space handle %d answered %q", space, got)
		}
		if got := errorIdAnswer(t, urnet_network_space_set_control_doh_urls, space, nil); got != testingErrorIdInternal {
			t.Errorf("set_control_doh_urls on space handle %d answered %q", space, got)
		}
	}
}

// A panic in the sdk call is recovered so it cannot unwind into C, and what
// it answers is the internal id, not the zero result. A nil space behind a
// live handle panics on its first field read.
func TestErrorIdExportAnswersInternalErrorForARecoveredPanic(t *testing.T) {
	space := newHandle((*sdk.NetworkSpace)(nil))
	defer handleRelease(space)
	if got := errorIdAnswer(t, urnet_network_space_set_vless_settings, space, nil); got != testingErrorIdInternal {
		t.Errorf("set_vless_settings answered %q after a panic", got)
	}
	if got := errorIdAnswer(t, urnet_network_space_set_control_doh_urls, space, nil); got != testingErrorIdInternal {
		t.Errorf("set_control_doh_urls answered %q after a panic", got)
	}
}
