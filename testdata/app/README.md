# SDK app JSON fixtures

| File | SDK call | Case |
|---|---|---|
| `listeners/list-this-device.json` | `Sidecar.Listeners().List({"include_own_view":false})` | Acknowledged disclosure and one configured device with no published entries. |
| `support/state-release-off.json` | `Sidecar.Support().State()` | Local Support readiness with the release gate off. |
| `agents/list-person-view.json` | `Sidecar.Agents().List()` | The member's agents in the person's view: the person's me, a working agent with its host, harness, model, status, task and newest summary, and its retired parent, on the laptop's island. |
| `agents/inbox.json` | `Sidecar.Agents().Inbox({})` | The person's threads: one with an agent, the person's message and the agent's reply with a ref, and a closed thread to every agent. |
| `agents/graph-agent.json` | `Sidecar.Agents().Graph({"agent":"fix"})` | The agent graph: two nodes, one in an enclave, a launch and a conversation edge, an unverified message counted, the enclave, and the chosen agent's summaries and threads. |
| `agents/send.json` | `Sidecar.Agents().Send({"to":"fix","subject":"status?","body":"How close is the upload fix?"})` | The person's message sent: its id, thread, repo and sequence, and the recipient's state. |
| `agents/state.json` | `Sidecar.Agents().State()` | The bot's active-agent count as the local backend writes the core's answer, over an agents repo that holds no card: none active. |
| `listeners/list-other-devices.json` | `Sidecar.Listeners().List({"include_own_view":false})` | Five devices: this phone; the person's laptop listing a socket, a forward with its end and a tls entry with its audience, the first two not from here (this phone's VPN is not up) and the tls entry blocked; the person's suspended tablet; a member's desktop withholding its list until the disclosure; and a tagged build box with no list yet. |
| `listeners/list-subnets.json` | `Sidecar.Listeners().List({"include_own_view":false})` | The same list with the laptop's subnet routes. |
| `listeners/list-subnets-incomplete.json` | `Sidecar.Listeners().List({"include_own_view":false})` | The same list with the subnet column left out whole as incomplete. |
| `listeners/plan-rule.json` | `Sidecar.Listeners().PlanRule({"sidecar":"<laptop>","kind":"socket","proto":"tcp","port":3000})` | A planned listeners rule for a blocked socket, who else it opens the socket to, its plan id and end, and that this device may add it. |
| `listeners/plan-rule-unplanned.json` | `Sidecar.Listeners().PlanRule({"sidecar":"<laptop>","kind":"socket","proto":"tcp","port":3000})` | No rule planned, and why: the network has no document. |
| `listeners/add-rule-stale.json` | `Sidecar.Listeners().AddRule("<plan>")` | An add of a plan never made, or one lapsed: stale, an answer and not an error. |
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
| `compute/spend-by-member.json` | `Sidecar.Compute().Spend({"by":"member"})` | The spend view by member over a three-day window: an inference line with its member's row named and a search line with a refund, the holds apart, the window's bounds and the services without charge. |
| `compute/charges.json` | `Sidecar.Compute().Charges({"cursor":"page-2"})` | A page of an agent's inference charge and a search charge, each id named, and the next page's cursor. |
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

`TestAppTeamStateGolden` and `TestAppTeamRefusalGoldens` read Team from the team test server with the person's sign-in,
and without a credential. `TestAppModelsGoldens`, `TestAppCalendarGoldens` and `TestAppComputeGoldens` call the remote
backend over a daemon answering the core's own types, which is the JSON the local core answers too (each surface's own
tests hold the two alike), and check that a Sidecar with no core answers an error and no JSON. `TestAppHarnessGoldens`
lists a remote agent after `NewAgent` and reads the run view on a local view over a run history with fixed ids.

`TestAppAgentsGoldens` calls Agents' remote backend over a daemon answering the core's own types (List, Inbox, Graph,
and Send, sent confirmed as the person's act), and writes State's golden as the local backend writes the core's count,
over an agents client whose repo holds no card: State reads only on the local backend, so the remote one answers
`ErrSidecarComputeNotBuilt` and no JSON. `TestAppComputeSpendGoldens` calls Spend and Charges on the remote backend,
each daemon answer the view the core's own labeler names from the server's answer, as ur daemon and the local core
both do. The local backend asks the app's 30 days; the golden's three-day window has the same shape.

`TestAppListenersOtherDevicesGoldens` lists the other devices' shapes on the real listeners component at a fixed time,
over files the core's own writer made, and checks that ur daemon's registered `listeners.view` answers the same bytes;
it also adds a plan never made on both backends (stale, an answer) and plans an entry no list holds (an error). The
phone's VPN is not up and the viewer installs no reach function, so the laptop's socket and forward read not from
here and its tls entry blocked, the closed direction. `TestAppListenersRuleAndSubnetGoldens` takes the subnet column
and PlanRule's answers from a daemon answering the core's own types: the column needs a Sidecar's config follower and
its compiled hosts, and a plan a verified config state, neither of which the SDK's tests build. The root's listeners
tests hold those paths.

`TestAppBotGoldensListed` checks that every case of the bot half exists and is named here with its call, that the bot
surfaces' folders hold nothing else, and that every file this table names exists. `TestAppBotGoldensFailPlantedChanges`
plants a field that changes type, is renamed, moves or is dropped in each bot golden and checks that the exact
comparison fails. `TestAppBotGoldensHoldNoSecret` checks that no bot golden holds a token, a secret, an address outside
the synthetic ranges or a mail address outside an example domain.

A refusal a call answers as an error (a malformed request, a Sidecar with no core) has no golden: its test checks the
error and the empty answer.

## Versions

Of the bot half, the Listeners list, PlanRule's and AddRule's answers and Agents' State carry `"v"` today. The other
object answers above have none yet. Each gains `"v": 1` in its own type (the core's, so ur daemon writes it too, or the
SDK's own struct) in QD-1846's follow-up, with its goldens regenerated in the same change; the tracks that changed
these surfaces (sdk-ui-agents, sdk-ui-spend, sdk-ui-bridge) have landed. Programs' status objects carry `"v": 1`; its List
is unversioned, as the other lists are. Harness's agents and Calendar's links are bare
lists. They stay unversioned until an app needs a versioned list, which then comes as a new call beside the old one.

## Not here yet

- Listeners' `lan_devices` and device roles: no SDK call answers them yet (lan_devices waits on a discovery track,
  QD-1863; roles on DESIGN-UI TM5 to TM7).
- Storage and Enclaves: no SDK call answers them yet, so no golden is made up for them. Programs' List with status
  and Status have goldens (above); its Show, Items and the sheets' pairs do not yet.
- Calls whose answers have no golden yet: Team's other actions, Harness's Work, Items, PrunePlan and history,
  Calendar's CheckLink and LinksToReplace, Models' Pulls, RemoteHarnesses, Agents' Broadcast (Send's shape), and
  Compute's Redeem, RaiseBudget and StorePurchase. Compute's Checkout answers a url, not JSON.

## Regenerating

Regenerate a fixture from the SDK root after an intentional contract change, then read the diff.

```sh
go test . -run '^TestAppListenersListGolden$' -args -update-app-goldens
go test . -run '^TestAppSupportStateGolden$' -args -update-app-goldens
go test . -run '^(TestAppTeamStateGolden|TestAppTeamRefusalGoldens|TestAppModelsGoldens|TestAppHarnessGoldens|TestAppCalendarGoldens|TestAppComputeGoldens)$' -args -update-app-goldens
go test . -run '^(TestAppAgentsGoldens|TestAppComputeSpendGoldens|TestAppListenersOtherDevicesGoldens|TestAppListenersRuleAndSubnetGoldens)$' -args -update-app-goldens
go test . -run '^(TestAppProgramsListGolden|TestAppProgramsStatusGolden)$' -args -update-app-goldens
```
