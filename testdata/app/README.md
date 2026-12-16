# SDK app JSON fixtures

| File | SDK call | Case |
|---|---|---|
| `listeners/list-this-device.json` | `Sidecar.Listeners().List({"include_own_view":false})` | Acknowledged disclosure and one configured device with no published entries. |
| `support/state-release-off.json` | `Sidecar.Support().State()` | Local Support readiness with the release gate off. |
| `programs/list-status.json` | `Sidecar.Programs().List({"status":true})` | Four programs on fixed sources, each row with its status object: one running, a favorite with no run, one idle on another device, one stopped. |
| `programs/status-working.json` | `Sidecar.Programs().Status(...)` | A running program's v1 status: its entry's plan of two steps, working, one approval waiting. |
| `programs/status-no-runs.json` | `Sidecar.Programs().Status(...)` | A program with no run seen: `"run": null`. |
| `programs/status-idle-elsewhere.json` | `Sidecar.Programs().Status(...)` | A program whose entry runs on another device, idle for five minutes, with no plan. |
| `programs/status-stopped.json` | `Sidecar.Programs().Status(...)` | A program whose last run was stopped at 12 of 20 steps. |

`TestAppSupportStateGolden` calls the SDK on a synthetic local Sidecar. It checks the full JSON answer and verifies
that a Sidecar without a backend returns the Support error with an empty answer.

`TestAppProgramsListGolden` and `TestAppProgramsStatusGolden` read the programs of one world of fixed ids and times
(`newTestAppPrograms`) through Programs() on the local backend; the app's program list (android's ProgramsJson) decodes
these bytes. A List without `status` carries no row status.

`TestAppListenersListGolden` compares the local SDK response with the same component's response through the daemon's
`listeners.view` method. Invalid list options return an SDK error with an empty answer.

Regenerate the fixture from the SDK root after an intentional contract change.

```sh
go test . -run '^TestAppListenersListGolden$' -args -update-app-goldens
go test . -run '^TestAppSupportStateGolden$' -args -update-app-goldens
go test . -run '^(TestAppProgramsListGolden|TestAppProgramsStatusGolden)$' -args -update-app-goldens
```
