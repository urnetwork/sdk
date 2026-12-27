//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
	"testing"

	"github.com/urnetwork/connect"
)

const (
	testTemplateShop   = "7a5b9d9e-0c0a-4c53-9a53-2f5e1ad9a001"
	testTemplateAPI    = "8b6cae0f-1d1b-4d64-8b64-3a6f2beab002"
	testTemplateTheirs = "9c7dbf10-2e2c-4e75-9c75-4b703cfbc003"
)

func testTemplateRepositories() *sidecarStorageRepositoriesReading {
	row := func(key string, name string, change func(row *SidecarStorageRepository)) *SidecarStorageRepository {
		row := &SidecarStorageRepository{Key: key, Name: name, Own: true, AccessId: SidecarStorageRepositoryWrites}
		if change != nil {
			change(row)
		}
		return row
	}
	return &sidecarStorageRepositoriesReading{rows: []*SidecarStorageRepository{
		row(testTemplateShop, "shop", nil),
		row(testTemplateAPI, "api", nil),
		row(testTemplateTheirs, "Api", func(row *SidecarStorageRepository) { row.Own = false }),
		row(testTemplateSchedule, "", nil),
		row(testTemplateEntry, "read", func(row *SidecarStorageRepository) { row.AccessId = SidecarStorageRepositoryReads }),
		row(testTemplateProgram, "begun", func(row *SidecarStorageRepository) { row.Unfinished = true }),
	}}
}

// A person picks one of their own repositories by its name. The core gets its id, which no
// page shows, and a repository on a git host is typed as before.
func TestTemplateIsPlannedForAPickedRepository(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTemplatesSource(SidecarTemplateInstall)
		source.listed = testTemplateRepositories()
		app := newTestTemplatesApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		connect.AssertEqual(t, 0, source.lists)

		app.vc.Choose("guardrails")
		form := app.settle().Form
		names := []string{}
		for _, row := range form.Repositories.getAll() {
			names = append(names, row.Name)
		}
		// two of one name are told apart, and one without a name by its id
		connect.AssertEqual(t, []string{"shop", "api (8b6cae0f)", "Api (9c7dbf10)", testTemplateSchedule}, names)
		connect.AssertEqual(t, SidecarReadContent, form.RepositoriesRead.State)
		connect.AssertEqual(t, []string{"", ""}, []string{form.Repository, form.RepositoryName})

		app.vc.SetRepository(form.Repositories.Get(0).Key)
		form = app.settle().Form
		connect.AssertEqual(t, []string{"", "shop"}, []string{form.Repository, form.RepositoryName})
		connect.AssertEqual(t, true, form.Whole)
		app.vc.Review()
		snapshot := app.settle()
		asked, _ := source.previewed[0].text("repository")
		connect.AssertEqual(t, testTemplateShop, asked)
		connect.AssertEqual(t, []string{"", "shop"}, []string{snapshot.Plan.Repository, snapshot.Plan.RepositoryName})

		app.vc.SetRepository("acme/api")
		form = app.settle().Form
		connect.AssertEqual(t, []string{"acme/api", ""}, []string{form.Repository, form.RepositoryName})
	})
}

// A list that can't be read leaves the field, and is read again when the person asks or
// comes back.
func TestTemplateRepositoriesAreReadAgain(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTemplatesSource(SidecarTemplateInstall)
		source.listErr = errors.New("lost")
		app := newTestTemplatesApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		app.vc.Choose("guardrails")
		app.vc.SetRepository("acme/api")
		form := app.settle().Form
		connect.AssertEqual(t, SidecarReadFailed, form.RepositoriesRead.State)
		connect.AssertEqual(t, 0, form.Repositories.Len())
		connect.AssertEqual(t, true, form.Whole)

		source.setRepositories(func() { source.listErr = nil })
		app.vc.Refresh()
		connect.AssertEqual(t, SidecarReadEmpty, app.settle().Form.RepositoriesRead.State)

		// one was made on the page of the storage
		app.vc.Stop()
		source.setRepositories(func() { source.listed = testTemplateRepositories() })
		app.vc.Start()
		form = app.settle().Form
		connect.AssertEqual(t, 4, form.Repositories.Len())
		connect.AssertEqual(t, "acme/api", form.Repository)
	})
}

// An update says the name of its program's repository, and offers no other.
func TestTemplateUpdateNamesItsRepository(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTemplatesSource(SidecarTemplateUpdate)
		source.listed = testTemplateRepositories()
		source.changePage = func(page map[string]any) {
			page["template_update"].(map[string]any)["repository"] = testTemplateShop
		}
		app := newTestTemplatesApp(t, ownerCtx, source)
		defer app.vc.Close()
		snapshot := app.plan()
		connect.AssertEqual(t, []string{"", "shop"}, []string{snapshot.Form.Repository, snapshot.Form.RepositoryName})
		connect.AssertEqual(t, 0, snapshot.Form.Repositories.Len())
		connect.AssertEqual(t, true, snapshot.Plan != nil)
		connect.AssertEqual(t, "shop", snapshot.Plan.RepositoryName)
	})
}
