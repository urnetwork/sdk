# SDK app JSON fixtures

| File | SDK call | Case |
|---|---|---|
| `listeners/list-this-device.json` | `Sidecar.Listeners().List({"include_own_view":false})` | Acknowledged disclosure and one configured device with no published entries. |
| `support/state-release-off.json` | `Sidecar.Support().State()` | Local Support readiness with the release gate off. |

`TestAppSupportStateGolden` calls the SDK on a synthetic local Sidecar. It checks the full JSON answer and verifies
that a Sidecar without a backend returns the Support error with an empty answer.

`TestAppListenersListGolden` compares the local SDK response with the same component's response through the daemon's
`listeners.view` method. Invalid list options return an SDK error with an empty answer.

Regenerate the fixture from the SDK root after an intentional contract change.

```sh
go test . -run '^TestAppListenersListGolden$' -args -update-app-goldens
go test . -run '^TestAppSupportStateGolden$' -args -update-app-goldens
```
