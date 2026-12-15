# SDK app JSON fixtures

| File | SDK call | Case |
|---|---|---|
| `listeners/list-this-device.json` | `Sidecar.Listeners().List({"include_own_view":false})` | Acknowledged disclosure and one configured device with no published entries. |
| `support/state-release-off.json` | `Sidecar.Support().State()` | Local Support readiness with the release gate off. |
| `team/state-team-admin.json` | `Sidecar.Team().State()` | A team network read with the person's sign-in, the person an Admin: two members, one removal the config still owes, a device, two auth keys, an OAuth client, a verified domain and the zone. |
| `team/state-no-credential.json` | `Sidecar.Team().State()` | No network credential: nothing read, the network part named unavailable with the credential code. |
| `team/invite-refused-credential.json` | `Sidecar.Team().Invite({"email":"priya@team-test.example"})` | An action without a network credential: ok false with the credential code, no error. |
| `models/catalog.json` | `Sidecar.Models().Catalog()` | A local model, a TEE model and one web search row, from the daemon's listing. |
| `models/recommended.json` | `Sidecar.Models().Recommended()` | The local model recommended, with its catalog entry. |
| `models/recommended-none-fits.json` | `Sidecar.Models().Recommended()` | No local model recommended, and the reason none fits. |
| `models/settings.json` | `Sidecar.Models().Settings()` | The person's models key: a default, an allow list, TEE only, the mail sign-in mode, a harness's tiers and an agent label's model. |
| `harness/agents.json` | `Sidecar.Harness().Agents()` | One idle agent the daemon started, as the remote backend lists it (a list: its items carry no context figures on this backend). |
| `harness/runs-with-tree.json` | `Sidecar.Harness().Runs({"run":"<run>","tree":true})` | One run continuing another, its bytes by nodes and blobs, the totals by agent, the member cap's warning and the run's tree. |
| `calendar/links.json` | `Sidecar.Calendar().Links()` | An ics link by its host alone and a writable default CalDAV link (a list). |
| `calendar/links-for-member-refused.json` | `Sidecar.Calendar().LinksForMember("<member>")` | The native member-bound read without an admission: the refusal with its code, no error. |
| `calendar/list.json` | `Sidecar.Calendar().List({"start":"2026-12-15","end":"2026-12-22","calendar":"personal"})` | A week of one calendar with one event. |
| `calendar/list-refused-no-link.json` | `Sidecar.Calendar().List({"start":"2026-12-15","end":"2026-12-22"})` | No calendar linked: the refusal with its code, no error. |
| `compute/balance.json` | `Sidecar.Compute().Balance()` | An active account's balance, held credit apart, a threshold top-up on and the monthly plan off, the indexer's days left, where the person may not buy and sales are open. |
| `compute/balance-refused.json` | `Sidecar.Compute().Balance()` | The api refused with a code: the refusal with its code and wait, no error. |
| `compute/packs-not-buyable.json` | `Sidecar.Compute().Packs("google_play")` | No products, with may_buy and sales_open saying why. |
| `compute/terms.json` | `Sidecar.Compute().Terms()` | The web search clause published at version 3 and accepted at version 2 by one member. |

`TestAppSupportStateGolden` calls the SDK on a synthetic local Sidecar. It checks the full JSON answer and verifies
that a Sidecar without a backend returns the Support error with an empty answer.

`TestAppListenersListGolden` compares the local SDK response with the same component's response through the daemon's
`listeners.view` method. Invalid list options return an SDK error with an empty answer.

`TestAppTeamStateGolden` and `TestAppTeamRefusalGoldens` read Team from the team test server with the person's sign-in,
and without a credential. `TestAppModelsGoldens`, `TestAppCalendarGoldens` and `TestAppComputeGoldens` call the remote
backend over a daemon answering the core's own types, which is the JSON the local core answers too (each surface's own
tests hold the two alike), and check that a Sidecar with no core answers an error and no JSON. `TestAppHarnessGoldens`
lists a remote agent after `NewAgent` and reads the run view on a local view over a run history with fixed ids.

`TestAppBotGoldensListed` checks that every case of the bot half exists and is named here with its call, that the bot
surfaces' folders hold nothing else, and that every file this table names exists. `TestAppBotGoldensFailPlantedChanges`
plants a field that changes type, is renamed, moves or is dropped in each bot golden and checks that the exact
comparison fails. `TestAppBotGoldensHoldNoSecret` checks that no bot golden holds a token, a secret, an address outside
the synthetic ranges or a mail address outside an example domain.

A refusal a call answers as an error (a malformed request, a Sidecar with no core) has no golden: its test checks the
error and the empty answer.

## Versions

Only the Listeners list and Support state carry `"v"` today. The other object answers above have none yet. Each gains
`"v": 1` in its own type (the core's, so ur daemon writes it too, or the SDK's own struct) once the tracks that change
its surface have landed, with its goldens regenerated in the same change (QD-1846). Harness's agents and Calendar's
links are bare lists. They stay unversioned until an app needs a versioned list, which then comes as a new call beside
the old one.

## Not here yet

- Agents (`Agents().List`, `Inbox`, `Graph` and the new `State`): after sdk-ui-agents lands, which changes them.
- Compute's `Spend` and `Charges`: after sdk-ui-spend lands, which changes the spend view to 30 days.
- Listeners' other shapes (another device's entries, withheld entries, a blocked entry's `opens_also`): after
  sdk-ui-bridge lands, which adds fields to the device rows. Its landing rewrites `listeners/list-this-device.json`.
- Storage, Programs and Enclaves: no SDK call answers them yet, so no golden is made up for them.

## Regenerating

Regenerate a fixture from the SDK root after an intentional contract change, then read the diff.

```sh
go test . -run '^TestAppListenersListGolden$' -args -update-app-goldens
go test . -run '^TestAppSupportStateGolden$' -args -update-app-goldens
go test . -run '^(TestAppTeamStateGolden|TestAppTeamRefusalGoldens|TestAppModelsGoldens|TestAppHarnessGoldens|TestAppCalendarGoldens|TestAppComputeGoldens)$' -args -update-app-goldens
```
