//go:build sidecar_page

package sdk

import "sync/atomic"

// As local_state_model_task.go, for as long as ur.io's page is open: a page has no LocalState.
var pageModelTask atomic.Value

func (self *Api) lastModelTask() string {
	task, _ := pageModelTask.Load().(string)
	return task
}

func (self *Api) keepModelTask(task string) {
	pageModelTask.Store(task)
}
