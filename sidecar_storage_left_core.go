//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"errors"

	"github.com/urnetwork/sidecar"
)

// What err says can't be kept, or has to be on before that can be said, nil for neither.
func sidecarStorageLeftOf(err error) *sidecarStorageLeftRepos {
	var holders *sidecar.StorageMoveHoldersError
	if errors.As(err, &holders) && len(holders.Devices) != 0 {
		repos := &sidecarStorageLeftRepos{}
		for _, device := range holders.Devices {
			repos.turnOn = append(repos.turnOn, newSidecarStorageMoveTurnOnRow(device.SidecarId.String(), device.DeviceName, device.Phone, device.HeardAtMs))
		}
		return repos
	}
	var left *sidecar.StorageMoveLeftError
	if !errors.As(err, &left) || len(left.All()) == 0 {
		return nil
	}
	repos := &sidecarStorageLeftRepos{}
	for _, repoId := range left.RepoIds {
		repos.repoIds = append(repos.repoIds, newId(repoId))
	}
	for _, repoId := range left.KeylessIds {
		repos.keylessIds = append(repos.keylessIds, newId(repoId))
	}
	return repos
}
