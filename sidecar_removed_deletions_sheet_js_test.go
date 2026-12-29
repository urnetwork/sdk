//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

import (
	"testing"

	"github.com/urnetwork/connect"
)

// The page's own Sidecar opens no sheet that deletes for good, and the frame's says whether its passkey can confirm one.
func TestRemovedDeletionsSheetIsTheFramesAlone(t *testing.T) {
	presence := &testPagePresence{}
	page := NewSidecarOfPage(t.Context(), nil)
	defer page.Close()
	page.SetPagePresence(presence)
	if page.OpenRemovedDeletionsSheetViewController(nil) != nil {
		t.Error("ur.io's page opened the sheet that deletes for good")
	}
	listed := page.OpenRemovedDeletionsViewController(nil)
	defer listed.Close()
	connect.AssertEqual(t, listed.CanUnlock(), false)

	frame := NewSidecarOfPageFrame(t.Context(), nil)
	defer frame.Close()
	frame.SetPagePresence(presence)
	sheet := frame.OpenRemovedDeletionsSheetViewController(nil)
	defer sheet.Close()
	connect.AssertEqual(t, sheet.CanUnlock(), true)
	presence.isAbsent = true
	connect.AssertEqual(t, sheet.CanUnlock(), false)
}
