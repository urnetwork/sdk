// SPDX-License-Identifier: MPL-2.0
package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// The most one make step of a package may take. Each takes minutes, the
// compilers of all platforms included. A tool that waits for something that
// never comes otherwise holds a release until somebody looks.
const packageStepLimit = 20 * time.Minute

// packageStepTimer starts the time of one run of a step.
var packageStepTimer = func() <-chan time.Time { return time.After(packageStepLimit) }

var errStoodStill = errors.New("stood still")

// packageStep runs make with a step's targets in a language's directory. A run
// that reaches the limit is ended with every process it started, after the log
// has their list, and the step runs once more. The error of a step that stands
// still twice says so.
func packageStep(dir string, environment map[string]string, targets ...string) error {
	step := "make " + strings.Join(targets, " ")
	err := limitedStep(dir, environment, targets)
	if errors.Is(err, errStoodStill) {
		fmt.Printf("SDK package %s: %s stood still for %v; it runs once more\n", filepath.Base(dir), step, packageStepLimit)
		err = limitedStep(dir, environment, targets)
		if errors.Is(err, errStoodStill) {
			return fmt.Errorf("%s stood still for %v, twice", step, packageStepLimit)
		}
	}
	if err != nil {
		return fmt.Errorf("%s: %w", step, err)
	}
	return nil
}

func limitedStep(dir string, environment map[string]string, targets []string) error {
	cmd := exec.Command("make", targets...)
	cmd.Dir = dir
	cmd.Env = withEnv(environment)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	group, err := startProcessGroup(cmd)
	if err != nil {
		return err
	}
	defer group.release()
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	select {
	case err := <-ended:
		return err
	case <-packageStepTimer():
		fmt.Printf("SDK package %s: these processes stood still:\n%s", filepath.Base(dir), group.list())
		group.kill()
		<-ended
		return errStoodStill
	}
}
