//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_connection_replaces_core.go -- the core's list of what removed devices
// could still sign in to, as rows (sidecar_connection_replaces.go).

import (
	"slices"

	"github.com/urnetwork/sidecar"
)

// What the core lists, one row a connection or calendar whatever number of removed
// devices held it, in the core's order.
func sidecarConnectionReplacesOf(views []*sidecar.ConnectionReplaceView) []*SidecarConnectionReplace {
	replaces := []*SidecarConnectionReplace{}
	for _, view := range views {
		if view == nil || view.RepoId == (sidecar.Id{}) {
			continue
		}
		key := view.RepoId.String()
		at := slices.IndexFunc(replaces, func(replace *SidecarConnectionReplace) bool { return replace.Key == key })
		if at < 0 {
			at = len(replaces)
			replace := &SidecarConnectionReplace{
				Key:         key,
				KindId:      string(view.Kind),
				Label:       sidecarShownName(view.Label),
				ServiceId:   view.Service,
				ServiceName: sidecarShownName(view.ServiceName),
				AccountName: sidecarShownName(view.Account),
				FormId:      string(view.Form),
				Host:        sidecarShownName(view.Host),
				DeviceNames: NewStringList(),
				Renewed:     view.Renewed,
				Gone:        view.Gone,
				CanReplace:  view.Here && view.Kind == sidecar.ReplaceKindConnection,
				KeepsOld:    view.KeepsOld,
				PageUrl:     view.Page,
			}
			if view.Form == sidecar.CalendarLinkFormCaldav {
				replace.ReachId = sidecarCalendarReachIdOf(view.Provider)
			}
			replaces = append(replaces, replace)
		}
		replace := replaces[at]
		if name := sidecarShownName(view.Device); name != "" && !slices.Contains(replace.DeviceNames.getAll(), name) {
			replace.DeviceNames.Add(name)
		}
		replace.LostOrStolen = replace.LostOrStolen || view.Compromise
		replace.Held = replace.Held || view.Reason == string(sidecar.ConnectionReplaceReasonHeld)
		// one offer that a new sign-in did not answer yet stands for all
		replace.Renewed = replace.Renewed && view.Renewed
	}
	return replaces
}
