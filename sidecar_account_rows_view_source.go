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
	person, _ := api.signedIn().person()
	return newSidecarViewSignedIn(api, func() (sidecarViewEnrollment, bool) {
		return sidecarViewEnrollment{networkId: person.networkId}, true
	})
}

type sidecarAccountRowsCoreOwner struct {
	owner     *Sidecar
	api       *Api
	ownerTeam *SidecarTeam
	member    sidecarViewMember
}

func newSidecarAccountRowsOwner(owner *Sidecar, api *Api) sidecarAccountRowsOwner {
	return &sidecarAccountRowsCoreOwner{
		owner:     owner,
		api:       api,
		ownerTeam: owner.Team(),
		member:    newSidecarViewPersonMember(owner, api),
	}
}

// See sidecarAccountRowsOwner.
func (self *sidecarAccountRowsCoreOwner) current() bool {
	return self.member.current()
}

// See sidecarAccountRowsOwner.
func (self *sidecarAccountRowsCoreOwner) listenTeam(changed func()) Sub {
	self.ownerTeam.SetApi(self.api)
	return self.ownerTeam.addViewListener(changed)
}

// See sidecarAccountRowsOwner.
func (self *sidecarAccountRowsCoreOwner) team() *sidecarAccountTeam {
	state := self.ownerTeam.viewStateOf(self.api)
	if state == nil {
		return nil
	}
	team := &sidecarAccountTeam{networkName: state.NetworkName, isTeam: state.Team, tier: state.Tier}
	if state.NetworkId != nil {
		team.networkId = state.NetworkId.String()
	}
	for _, unavailable := range state.Unavailable {
		if unavailable.Part == sidecarTeamPartNetwork || unavailable.Code == sidecarTeamCodeSignedOut || unavailable.Code == sidecarTeamCodeCredential {
			team.refused = true
		}
	}
	return team
}

// See sidecarAccountRowsOwner.
func (self *sidecarAccountRowsCoreOwner) listenWaiting(waiting func(count int64)) Sub {
	return sidecarAdmissionsWaiting(self.owner, waiting)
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
	return sidecarListenStarted(self.owner.ctx, func() (Sub, error) {
		return self.owner.Listeners().AddListener(sidecarAccountDevicesListener(changed))
	}, changed), nil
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

type sidecarAccountDevicesListener func()

func (self sidecarAccountDevicesListener) OnListenersChanged() {
	self()
}

func (self sidecarAccountDevicesListener) OnUiRequest(requestJson string) {}
