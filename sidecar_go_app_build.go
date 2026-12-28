//go:build !ios_extension && !sidecar_http && !js

// Builds of Go apps on a phone (sidecar DESIGN-COMPUTE.md section 58, CO-193): the core's driver plans them (goappbuilder),
// and each call of the compiler and the linker is one program in the app's web engine. ur.io's page Worker holds the
// member's keys and links nothing that builds: sidecar_go_app_build_page.go is its half.
package sdk

import (
	"context"
	"errors"
	"maps"
	"slices"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/goapp"
	"github.com/urnetwork/sidecar/goappbuilder"
)

const goAppsInPage = false

// What builds keep in memory between them, while the app is open.
const goAppKeptMaxByteCount = 64 * 1024 * 1024

var errGoAppNoTools = errors.New("this app came without the Go compiler")

// Every build holds the engine from its start to its end, so the compiler is loaded once for all of its calls.
type goAppPhoneBuilder struct {
	tools   *goAppTools
	builder *goappbuilder.GoAppBuilder
}

// The toolchain is among the app's own files, so what the builder answers never changes.
func newGoAppWebBuilder(tools *goAppTools, openModuleSession func(ctx context.Context) (sidecar.FetchSession, error), _ func()) sidecar.GoAppBuilder {
	return &goAppPhoneBuilder{tools: tools, builder: goappbuilder.NewGoAppBuilder(&goappbuilder.GoAppBuilderArgs{
		ReadManifest:      tools.readManifest,
		Runner:            &goAppPhoneToolRunner{tools: tools},
		OpenModuleSession: openModuleSession,
		Store:             tools.kept,
		Cache:             tools.kept,
	})}
}

// See sidecar.GoAppBuilder.
func (self *goAppPhoneBuilder) GoAppToolchain() (goVersion string, toolsByteCount int64) {
	return self.builder.GoAppToolchain()
}

// See sidecar.GoAppBuilderLimit. Whether a phone's web view is too old is known after the first build, which has nothing to
// download.
func (self *goAppPhoneBuilder) GoAppCannotBuild() string {
	return self.tools.cannotBuild()
}

// See sidecar.GoAppBuilder.
func (self *goAppPhoneBuilder) BuildGoApp(ctx context.Context, run *sidecar.GoAppBuildRun) (*sidecar.GoAppBuilt, error) {
	if !self.tools.hasToolchain {
		return nil, errGoAppNoTools
	}
	_, release := self.tools.hold()
	defer release()
	return self.builder.BuildGoApp(ctx, run)
}

type goAppPhoneToolRunner struct {
	tools *goAppTools
}

// See goapp.ToolRunner. Calls wait for one another. The tool runs at the top of files of its own, so a call's paths are
// that folder's.
func (self *goAppPhoneToolRunner) RunTool(ctx context.Context, call *goapp.ToolCall) (*goapp.ToolResult, error) {
	tool := &goAppTool{module: goAppToolModule, args: append([]string{goAppToolName}, call.Arguments...)}
	for _, path := range slices.Sorted(maps.Keys(call.PathFiles)) {
		file := call.PathFiles[path]
		tool.files = append(tool.files, goAppToolFile{path: goAppEnginePath(path), name: file.ToolchainFile, content: file.Content})
	}
	for _, path := range call.OutputPaths {
		tool.outputs = append(tool.outputs, goAppEnginePath(path))
	}
	result, err := self.tools.runTool(ctx, tool)
	if err != nil {
		return nil, err
	}
	toolResult := &goapp.ToolResult{ExitCode: result.exitCode, Stdout: result.stdout, Stderr: result.stderr, PathOutputs: map[string][]byte{}}
	for path, output := range result.outputs {
		toolResult.PathOutputs[goAppDriverPath(path)] = output
	}
	return toolResult, nil
}
