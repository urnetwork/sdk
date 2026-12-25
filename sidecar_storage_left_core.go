//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"errors"

	"github.com/urnetwork/sidecar"
)

// What err says can't be kept, nil for none.
func sidecarStorageLeftOf(err error) *sidecarStorageLeftRepos {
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
