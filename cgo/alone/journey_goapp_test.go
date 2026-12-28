//go:build sidecar_alone

package alone

// journey_goapp_test.go -- journey E, Go apps: a small program that the person has made, changed, built and run in the app,
// with nothing else installed on the device.

import (
	"os"
	"path/filepath"
	"testing"
)

// A Go app with a page of its own.
const plantsPage = `package main

import (
	"fmt"
	"net/http"
)

func main() {
	fmt.Println("the plants' page stands")
	http.ListenAndServe(":80", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "Water them on Monday.")
	}))
}
`

// T13, T73 to T76: made with a name, built and run as it is. Then its source is changed: it is built again, asks again what
// it may do, runs until its person stops it, and with a fault in it the build says where.
func TestJourneyMakesAGoApp(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.Pay(Pro)
		app.SetUp()
		app.AwaitOnline()
		if app.ur != nil {
			folder := filepath.Join(app.directory, "plants")
			if err := os.MkdirAll(folder, 0o700); err != nil {
				t.Fatal(err)
			}
			for name, content := range map[string]string{"main.go": plantsPage, "go.mod": "module app.example/plants\n\ngo 1.27\n"} {
				if err := os.WriteFile(filepath.Join(folder, name), []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			app.Ur("go", "build", folder)
			run := app.Terminal("go", "run", folder)
			run.Await("Run it? [y/N] ")
			run.Type("y")
			run.Await("the plants' page stands")
			app.Ur("go", "stop", "plants")
			run.AwaitEnd()
			return
		}
		plants := app.MakeGoApp("plants")
		if built := plants.Build(); built.Number("file.byte_count") == 0 {
			t.Fatalf("%s doesn't build a new Go app: %s", app.Name, built)
		}
		plants.Run()
		plants.AwaitLog("Hello from plants")
		plants.AwaitState("finished")

		plants.Change("main.go", plantsPage+"\nfunc broken() { return 1 }\n")
		if built := plants.Build(); len(built.List("faults.rows")) == 0 || built.List("faults.rows")[0].Text("path") != "main.go" {
			t.Fatalf("%s doesn't say where the fault is: %s", app.Name, built)
		}
		plants.Change("main.go", plantsPage)
		plants.Build()
		plants.Run("listen")
		plants.AwaitLog("the plants' page stands")
		plants.AwaitState("running")
		plants.page.Act("StopGoApp", "")
		plants.AwaitState("stopped")
	})
}
