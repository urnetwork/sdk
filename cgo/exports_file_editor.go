package main

// exports_file_editor.go -- the bytes that the file editor's screens draw. The generator maps no []byte result, so these
// two are written by hand (gen/gen.go and gen/hpp.go declare them).

/*
#include <stdbool.h>
#include <stdint.h>
*/
import "C"

import "github.com/urnetwork/sdk"

// The open picture or PDF file as it is drawn from, empty for any other.
//
//export urnet_file_editor_view_controller_get_file
func urnet_file_editor_view_controller_get_file(self C.uint64_t, out *C.uint8_t, inoutLen *C.int32_t) C.bool {
	defer cgoGuard("urnet_file_editor_view_controller_get_file")
	self_, ok := resolveHandle[*sdk.FileEditorViewController](uint64(self), "urnet_file_editor_view_controller_get_file")
	if !ok || self_ == nil {
		return C.bool(false)
	}
	return copyOut(out, inoutLen, self_.GetFile())
}

// A picture that stands in a page, by the key that its row has. Empty for a key that is gone.
//
//export urnet_file_editor_view_controller_get_picture
func urnet_file_editor_view_controller_get_picture(self C.uint64_t, key *C.char, out *C.uint8_t, inoutLen *C.int32_t) C.bool {
	defer cgoGuard("urnet_file_editor_view_controller_get_picture")
	self_, ok := resolveHandle[*sdk.FileEditorViewController](uint64(self), "urnet_file_editor_view_controller_get_picture")
	if !ok || self_ == nil {
		return C.bool(false)
	}
	return copyOut(out, inoutLen, self_.GetPicture(goString(key)))
}
