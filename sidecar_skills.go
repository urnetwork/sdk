//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"context"
	"path/filepath"

	"github.com/urnetwork/connect/releasesig"
	"github.com/urnetwork/sidecar"
	// the shell of the Harness on this device (sidecar DESIGN-COMPUTE.md section 61.7)
	_ "github.com/urnetwork/sidecar/scriptevs"
	"github.com/urnetwork/sidecar/skillhub"
	"github.com/urnetwork/sidecar/skillpack"
)

const sidecarSkillsDirectory = "skills"

// Gives the core the skills that its agents find on this device (sidecar DESIGN-COMPUTE.md section 60.4): SkillHub's
// library, which the app downloads by itself, whole on a computer and the texts alone on a phone, where the download waits
// for a connection that costs nothing by the byte. Without it the app is as it was, so a failure is only logged.
func startSidecarSkills(ctx context.Context, core *sidecar.Sidecar, stateDir string, isPhone bool, log sidecar.Logger) {
	err := func() error {
		skills, err := core.Skills()
		if err != nil {
			return err
		}
		apiUrl, _, err := skills.Api()
		if err != nil {
			return err
		}
		args := &skillhub.HostArgs{Directory: filepath.Join(stateDir, sidecarSkillsDirectory), Kind: skillpack.KindFull, Keys: releasesig.ReleaseKeys,
			ApiUrl: apiUrl, Clock: sidecar.RealClock{}, Log: log}
		if isPhone {
			args.Kind = skillpack.KindText
			args.Unmetered = func() bool {
				conditions, _ := core.SearchConditions()
				return conditions.Unmetered
			}
		}
		host, err := skillhub.NewHost(ctx, args)
		if err != nil {
			return err
		}
		return host.Attach(skills)
	}()
	if err != nil {
		log.Warningf("[skills]this app finds no skills: %s", err)
	}
}
