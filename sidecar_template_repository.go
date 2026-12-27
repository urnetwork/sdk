//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"errors"

	"github.com/urnetwork/sidecar"
)

// Why a repository gets no plan of a template (SidecarTemplateRepositoryProblem.Id). Each
// is a sentence, templates_repository_ and the id. Keep these untyped so gomobile exports
// them on every app platform.
const (
	// none of the connections reads it
	SidecarTemplateRepositoryConnect = "connect"
	// both Name and Other do
	SidecarTemplateRepositoryTwoConnections = "two_connections"
	// the connection Name is for some models alone, may not write to it, or can't read it
	SidecarTemplateRepositoryModels = "models"
	SidecarTemplateRepositoryWrite  = "write"
	SidecarTemplateRepositoryRead   = "read"
	// its host takes no draft pull request from here
	SidecarTemplateRepositoryHost = "host"
	// its host calls it Name
	SidecarTemplateRepositoryRenamed = "renamed"
	// the enclave Name may not write to it
	SidecarTemplateRepositoryEnclave = "enclave"
	SidecarTemplateRepositoryEmpty   = "empty"
	SidecarTemplateRepositoryLarge   = "large"
	// what was typed names none
	SidecarTemplateRepositoryName = "name"
	// one on a git host, in a browser
	SidecarTemplateRepositoryBrowser = "browser"
)

// What the person can do then (SidecarTemplateRepositoryProblem.WayId), "" for another
// repository.
const (
	// the page of the connections: to connect a git host, or to change one
	SidecarTemplateRepositoryWayConnections = "connections"
	// who may write to the repository, on its page in Storage
	SidecarTemplateRepositoryWayAccess = "access"
)

// Why there is no plan for the repository of the form, and the way out. Immutable.
type SidecarTemplateRepositoryProblem struct {
	// SidecarTemplateRepository* and SidecarTemplateRepositoryWay* values
	Id    string `json:"id"`
	WayId string `json:"way_id"`
	// what the sentence names, untrusted; "" where it names none
	Name  string `json:"name"`
	Other string `json:"other"`
	// the way access: the SidecarStorageRepository.Key of its page, "" where that isn't
	// known, and then the list in Storage is the way
	RepositoryKey string `json:"repository_key"`
}

var sidecarTemplateRepositoryWays = map[string]string{
	SidecarTemplateRepositoryConnect:        SidecarTemplateRepositoryWayConnections,
	SidecarTemplateRepositoryTwoConnections: SidecarTemplateRepositoryWayConnections,
	SidecarTemplateRepositoryModels:         SidecarTemplateRepositoryWayConnections,
	SidecarTemplateRepositoryWrite:          SidecarTemplateRepositoryWayConnections,
	SidecarTemplateRepositoryRead:           SidecarTemplateRepositoryWayConnections,
	SidecarTemplateRepositoryEnclave:        SidecarTemplateRepositoryWayAccess,
	SidecarTemplateRepositoryHost:           "",
	SidecarTemplateRepositoryRenamed:        "",
	SidecarTemplateRepositoryEmpty:          "",
	SidecarTemplateRepositoryLarge:          "",
	SidecarTemplateRepositoryName:           "",
	SidecarTemplateRepositoryBrowser:        "",
}

// How many names the sentence of each has, where it has any.
var sidecarTemplateRepositoryNameCounts = map[string]int{
	SidecarTemplateRepositoryTwoConnections: 2,
	SidecarTemplateRepositoryModels:         1,
	SidecarTemplateRepositoryWrite:          1,
	SidecarTemplateRepositoryRead:           1,
	SidecarTemplateRepositoryRenamed:        1,
	SidecarTemplateRepositoryEnclave:        1,
}

// The core's refusal of the repository, from this device or its daemon; nil for another
// failure.
func sidecarTemplateRepositoryRefused(err error) *sidecar.ProgramTemplateRefusedError {
	var refused *sidecar.ProgramTemplateRefusedError
	if errors.As(err, &refused) {
		return refused
	}
	var control *sidecarControlError
	if errors.As(err, &control) && errors.As(control.TemplateRepository, &refused) {
		return refused
	}
	return nil
}

// What the form says of err, nil for a failure that isn't the repository's, and for one
// that this app has no sentence for.
func newSidecarTemplateRepositoryProblem(err error) *SidecarTemplateRepositoryProblem {
	refused := sidecarTemplateRepositoryRefused(err)
	if refused == nil {
		return nil
	}
	way, ok := sidecarTemplateRepositoryWays[refused.Code]
	if !ok {
		return nil
	}
	problem := &SidecarTemplateRepositoryProblem{Id: refused.Code, WayId: way}
	count := sidecarTemplateRepositoryNameCounts[refused.Code]
	if 0 < count {
		problem.Name = sidecarShownText(refused.Name)
	}
	if 1 < count {
		problem.Other = sidecarShownText(refused.Other)
	}
	if way == SidecarTemplateRepositoryWayAccess {
		if id, err := sidecar.ParseId(refused.Repository); err == nil && id != (sidecar.Id{}) {
			problem.RepositoryKey = id.String()
		}
	}
	if 0 < count && problem.Name == "" || 1 < count && problem.Other == "" {
		// its sentence would have a gap
		return nil
	}
	return problem
}
