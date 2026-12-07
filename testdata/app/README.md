# SDK app JSON fixtures

| File | SDK call | Case |
|---|---|---|
| `support/state-release-off.json` | `Sidecar.Support().State()` | Local Support readiness with the release gate off. |

`TestAppSupportStateGolden` calls the SDK on a synthetic local Sidecar. It checks the full JSON answer and verifies
that a Sidecar without a backend returns the Support error with an empty answer.

Regenerate the fixture from the SDK root after an intentional contract change.

```sh
go test . -run '^TestAppSupportStateGolden$' -args -update-app-goldens
```
