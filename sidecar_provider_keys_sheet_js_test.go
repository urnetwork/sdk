//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

import (
	"testing"

	"github.com/urnetwork/connect"
)

// The page's own Sidecar opens no sheet of the provider keys, and the frame's says whether its passkey can confirm one.
func TestProviderKeySheetIsTheFramesAlone(t *testing.T) {
	presence := &testPagePresence{}
	page := NewSidecarOfPage(t.Context(), nil)
	defer page.Close()
	page.SetPagePresence(presence)
	if page.OpenProviderKeySheetViewController(nil) != nil {
		t.Error("ur.io's page opened the sheet that a key is typed into")
	}

	frame := NewSidecarOfPageFrame(t.Context(), nil)
	defer frame.Close()
	frame.SetPagePresence(presence)
	sheet := frame.OpenProviderKeySheetViewController(nil)
	defer sheet.Close()
	connect.AssertEqual(t, sheet.CanConfirm(), true)
	presence.isAbsent = true
	connect.AssertEqual(t, sheet.CanConfirm(), false)
}
