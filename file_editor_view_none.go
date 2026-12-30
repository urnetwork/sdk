//go:build js && !sidecar_page

package sdk

import (
	"context"
)

// sdk.wasm's file editor: none. What reads documents is the core's own (sidecar's filedoc), which ur.io's site and the
// browser extension don't load (TestTheBrowserProgramLinksNoCore). ur.io's page has the editor in its Worker's program.
type FileEditorViewController struct{}

func newFileEditorViewController(parent context.Context) *FileEditorViewController {
	return &FileEditorViewController{}
}

func (self *FileEditorViewController) Start() {}

func (self *FileEditorViewController) Stop() {}

func (self *FileEditorViewController) Close() {}
