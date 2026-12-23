//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_account_rows_view_source.go -- what Account's rows say of a Sidecar,
// from the Team and Bridge that it already reads for their own pages.

import (
	"context"
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// Whose place and team the list shows: the person signed in to api. Its Sidecar
// comes and goes, so no enrollment ends the list.
func newSidecarAccountRowsMember(api *Api) sidecarViewMember {
	person, _ := sidecarViewPersonOf(api.networkCredential())
	return newSidecarViewSignedIn(api, func() (sidecarViewEnrollment, bool) {
		return sidecarViewEnrollment{networkId: person.networkId}, true
	})
}

type sidecarAccountRowsCoreOwner struct {
	*sidecarTeamCoreSource
	member sidecarViewMember
}

func newSidecarAccountRowsOwner(owner *Sidecar, api *Api) sidecarAccountRowsOwner {
	return &sidecarAccountRowsCoreOwner{
		sidecarTeamCoreSource: newSidecarTeamViewSource(owner, api),
		member:                newSidecarViewPersonMember(owner, api),
	}
}

// See sidecarAccountRowsOwner.
func (self *sidecarAccountRowsCoreOwner) current() bool {
	return self.member.current()
}

// See sidecarAccountRowsOwner.
func (self *sidecarAccountRowsCoreOwner) deviceCount(ctx context.Context) (int64, error) {
	listJson, err := self.owner.Listeners().List("{}")
	if err != nil {
		return 0, err
	}
	list := &struct {
		Devices []struct{} `json:"devices"`
	}{}
	if err := json.Unmarshal([]byte(listJson), list); err != nil {
		return 0, err
	}
	return int64(len(list.Devices)), nil
}

// See sidecarAccountRowsOwner.
func (self *sidecarAccountRowsCoreOwner) listenDevices(changed func()) (Sub, error) {
	return self.owner.Listeners().AddListener(&sidecarBridgeListsListener{changed: changed, asked: func() {}})
}

// See sidecarAccountRowsOwner.
func (self *sidecarAccountRowsCoreOwner) areas() (map[string]sidecarAccountArea, error) {
	view, err := self.owner.areas()
	if err != nil {
		return nil, err
	}
	areas := map[string]sidecarAccountArea{}
	for _, area := range view.Areas {
		areas[area.Area] = sidecarAccountArea{notBuilt: area.State == sidecar.SidecarAreaNotBuilt, reasonId: area.Reason}
	}
	return areas, nil
}

// See sidecarAccountRowsOwner.
func (self *sidecarAccountRowsCoreOwner) listenAreas(changed func()) Sub {
	return self.owner.AddAreasListener(sidecarAccountAreasListener(changed))
}

type sidecarAccountAreasListener func()

func (self sidecarAccountAreasListener) OnAreasChanged(areasJson string) {
	self()
}
