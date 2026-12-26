//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

// ur.io's page tunes a model's settings itself (sidecar's DESIGN-COMPUTE 55.17). This Worker has the person's Sidecar, their
// credentials and the Harness, and plays each run. The tasks, the search and the verdicts are a second program
// (cmd/sidecartuningwasm), which few people need. It runs in a Worker of its own as the mail's proof does, so its judging
// never holds this one up and its memory goes with it. It is loaded for the first question it alone can answer, and ends a
// while after the last one, never under a run (sidecar's tuning/program_page.go).
//
// What crosses the channel is the tasks, the model's name, the settings, what a run left in its files and what it cost. No
// key and nothing else of the person's does. Both ends are the key origin's own.

package main

import (
	"context"

	"github.com/urnetwork/sidecar/tuning"
)

// What worker.js is asked for (pageProgramFunctionName).
const pageTuningProgramName = "tuning"

// See tuning.ProgramPort.
type pageTuningPort struct {
	port *pagePort
}

// The way to a new tuning program. Whether it could be loaded shows at the first Next.
func openPageTuningProgram(ctx context.Context) (tuning.ProgramPort, error) {
	return &pageTuningPort{port: openPagePort(pageProgramFunctionName, pageTuningProgramName)}, nil
}

func (self *pageTuningPort) Send(message []byte) {
	self.port.send(message)
}

func (self *pageTuningPort) Next() ([]byte, error) {
	message, reason := self.port.next()
	if message == nil {
		return nil, tuning.ProgramGone(reason)
	}
	return message, nil
}

func (self *pageTuningPort) Close() {
	self.port.close()
}
