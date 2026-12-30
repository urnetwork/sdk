# SDK app JSON fixtures

| File | SDK call | Case |
|---|---|---|
| `book/state.json` | `Sidecar.GetMail().Book().State()` | The whole book: coverage and its copy, the admin and two id addresses, a group with two members, two categories with a site entry under one, an id's entry and the two people. No password, note or TOTP secret. |
| `book/state-unavailable.json` | `Sidecar.GetMail().Book().State()` | The vault not consented and the coverage not told: both parts named unavailable with their codes, the rest read. |
| `book/check-address-available.json` | `Sidecar.GetMail().Book().CheckAddress("receipts")` | A free address: the address it would be and available true. |
| `book/check-address-taken.json` | `Sidecar.GetMail().Book().CheckAddress("sam")` | An address another holds: available false with the reason taken. |
| `book/create-address.json` | `Sidecar.GetMail().Book().CreateAddress({"local_part":"receipts"})` | An address made: ok true with the address. |
| `book/create-address-refused-taken.json` | `Sidecar.GetMail().Book().CreateAddress({"local_part":"receipts"})` | A refusal: ok false with the MAIL_ code and its message, no error. |
| `book/delete-address-approval.json` | `Sidecar.GetMail().Book().DeleteAddress({"local_part":"receipts"})` | An outward action the approval gate holds: ok false with the approval id, no error. |
| `book/create-group.json` | `Sidecar.GetMail().Book().CreateGroup({"local_part":"trip","display_name":"Trip","member_ids":["<me>","<member>"]})` | A group made: its repo id and both members added. |
| `book/add-group-members-partial.json` | `Sidecar.GetMail().Book().AddGroupMembers({"group":"family","member_ids":["<me>","<member>"]})` | One member added and one refused with its code and message: ok false. |
| `book/pause-category.json` | `Sidecar.GetMail().Book().PauseCategory({"address":"otter-4821","paused":true})` | An action that made nothing to name (PauseCategory, BurnCategory, DeleteAddress, RemoveGroupMember, SetInboxSettings, DeleteEntry): ok true alone. |
| `book/create-category.json` | `Sidecar.GetMail().Book().CreateCategory({"site":"shop.example"})` | A category made: its address, label, vault entry and coverage copy. |
| `book/create-category-no-vault-entry.json` | `Sidecar.GetMail().Book().CreateCategory({"site":"news.example"})` | A category made whose vault entry was not written: ok true with no_vault_entry and the line that says to make it again, no entry id. |
| `book/entry.json` | `Sidecar.GetMail().Book().Entry("<entry>")` | One vault entry with its (synthetic) password and notes, never its TOTP secret. |
| `book/put-entry.json` | `Sidecar.GetMail().Book().PutEntry({"title":"news.example","password":"<password>"})` | An entry made: its id and the entry as stored. |
| `book/codes.json` | `Sidecar.GetMail().Book().Codes(0)` | A vault TOTP code and a sign-in code mail brought, in the order the backend gave them. |
| `book/used-at.json` | `Sidecar.GetMail().Book().UsedAt("<entry>")` | The one domain an entry's address got mail from. |
| `book/state-rotated.json` | `Sidecar.GetMail().Book().State()` | The book with otter-4821 rotated to kite-0042: one category under its current label with its current address, its addresses oldest first with the old one's rotation and end, and the site still at the old address. |
| `book/rotate-address.json` | `Sidecar.GetMail().Book().RotateAddress({"address":"shop@kite-0042.net.example","stop_now":true})` | A category's address rotated: the new address and label, the old address and when it ends. An approval the gate holds answers as `delete-address-approval.json` does. |
| `book/entry-passkey.json` | `Sidecar.GetMail().Book().Entry("<entry>")` | A vault entry holding a passkey: its public parts (credential id, rp id, user handle and name, when made), never its private key. |
| `book/create-passkey.json` | `Sidecar.GetMail().Book().CreatePasskey({"entry_id":"<entry>","rp_id":"shop.example","user_handle":"<handle>","user_name":"shopper","challenge":"<challenge>","origin":"https://shop.example","user_verified":true})` | A passkey made: WebAuthn's RegistrationResponseJSON in base64url, with clientDataJSON since the core built the client data (the backend's synthetic bytes). |
| `book/create-passkey-refused-stands.json` | `Sidecar.GetMail().Book().CreatePasskey({"entry_id":"<entry>","rp_id":"shop.example","user_handle":"<handle>","user_name":"shopper","challenge":"<challenge>","origin":"https://shop.example","user_verified":true})` | The entry's passkey stands and the request did not say replace: ok false with MAIL_PASSKEY_STANDS, for the app to ask the person. The other passkey codes share the shape. |
| `book/passkey-assertion.json` | `Sidecar.GetMail().Book().GetPasskeyAssertion({"entry_id":"<entry>","rp_id":"shop.example","client_data_hash":"<hash>","allow_credentials":["<credential>"]})` | An assertion over the platform's client data hash: AuthenticationResponseJSON with no clientDataJSON. |
| `book/generate-password.json` | `Sidecar.GetMail().Book().GeneratePassword({"policy":{"length":8,"classes":["digits"]}})` | A password drawn on a consented local book. The draw is random, so the test checks it against the policy and writes `<drawn>` in its place. |
| `book/generate-password-unavailable.json` | `Sidecar.GetMail().Book().GeneratePassword({"policy":{"length":8,"classes":["digits"]}})` | No local book (ur daemon's backend, or the scripted one): ok false with MAIL_UNAVAILABLE. |
| `inbox/state.json` | `Sidecar.GetMail().Inbox().State()` | Unread counts: one id address, one burner, the All inboxes count and the newest message. |
| `inbox/state-unavailable.json` | `Sidecar.GetMail().Inbox().State()` | The counts unreadable: empty lists and the unread part named unavailable with its code. |
| `inbox/list.json` | `Sidecar.GetMail().Inbox().List({"inboxes":true,"limit":2})` | A page of All inboxes: an id address's message with its sign-in code and a burner's message the filter called spam, and the next page's cursor. |
| `inbox/list-empty.json` | `Sidecar.GetMail().Inbox().List({"folder":"archive"})` | An empty folder: an empty messages list, never null, and no cursor. |
| `inbox/read.json` | `Sidecar.GetMail().Inbox().Read("<message>")` | One message read: its header, its text alone, an attachment as a ur:// link, the label's statement and the reply address. |
| `inbox/read-refused-invalid.json` | `Sidecar.GetMail().Inbox().Read("202611")` | An id out of shape: ok false with MAIL_INVALID and its message, no error. |
| `inbox/flag.json` | `Sidecar.GetMail().Inbox().Flag({"ids":["<message>","<message>"],"verdict":"not_spam","seen":true})` | Two messages flagged, the filter taught by both. |
| `inbox/status.json` | `Sidecar.GetMail().Inbox().Status()` | Mail on, this device receiving, and no mail indexer, with the prompt. |
| `inbox/unsubscribe-pending.json` | `Sidecar.GetMail().Inbox().Unsubscribe("<message>")` | The first tap: the outward request waits on an approval, with its id. |
| `inbox/unsubscribe-sent.json` | `Sidecar.GetMail().Inbox().Unsubscribe("<message>")` | Once approved: sent, with the list's HTTP status. A list that refused answers the same shape with state refused. |
| `inbox/unsubscribe-refused-signature.json` | `Sidecar.GetMail().Inbox().Unsubscribe("<message>")` | No signature that passed at reception covers the list fields: ok false with MAIL_UNSUBSCRIBE_SIGNATURE, no error. The other MAIL_UNSUBSCRIBE_ codes share the shape. |
| `support/conversation.json` | `Sidecar.Support().Conversation({"status":"in_progress"})` | The whole conversation: an item read with the person's message and support's reply, and a message still in the outbox. |
| `support/conversation-page.json` | `Sidecar.Support().Conversation({"limit":20})` | A page: the item with a message's file and log bundle, an unread reply, the next cursor and the outbox. |
| `support/send-queued.json` | `Sidecar.Support().Send({"text":"<text>","entry":"100171","logs":true})` | A message queued on an item with its log bundle's manifest. |
| `support/send-approval-pending.json` | `Sidecar.Support().Send({"text":"<text>"})` | A message waiting on an approval, with its approval id. |
| `support/send-refused-release-off.json` | `Sidecar.Support().Send({"text":"<text>"})` | The release's switch off, on a real local core: the refusal, its line and its fields with State's reason, no error. |
| `support/send-refused-secret-warned.json` | `Sidecar.Support().Send({"text":"<text>","files":[<file>,<file>]})` | The scan warned on a secret in the second file: the refusal with the pattern's class, its offset and the file's index, no error; the app sends again with secret_confirmed. |
| `support/send-refused-file.json` | `Sidecar.Support().Send({"text":"<text>","files":[<file>,<file>]})` | A file of no type the form takes: the refusal with the file's index, no error. |
| `support/send-refused-too-long.json` | `Sidecar.Support().Send({"text":"<text>"})` | Text past the bound: the refusal's code alone, no error. |
| `support/send-refused-disclosure-required.json` | `Sidecar.Support().Send({"text":"<text>"})` | A newer support disclosure to read first: the refusal with the disclosure's id, no error. |
| `support/send-refused-rate-limited.json` | `Sidecar.Support().Send({"text":"<text>"})` | Past the hour's limit: the refusal with the wait in milliseconds, no error. |
| `support/settings.json` | `Sidecar.Support().Settings()` | The person's switches and the network's restrictions. |
| `support/logs.json` | `Sidecar.Support().Logs({"sent":"<client_ref>"})` | A sent message's log bundle: its document's header and two events, and its manifest. |
| `support/update.json` | `Sidecar.Support().AddListener(listener): OnUpdate(updateJson)` | One update a listener hears: an item fixed, its enumerated fields alone. |
| `support/update-settings.json` | `Sidecar.Support().AddListener(listener): OnUpdate(updateJson)` | The update a listener hears when the person's switches or the network's restrictions change: type settings with an empty entry, after which Settings reads the change. |
| `support/notification-reply.json` | `Sidecar.Support().AddNotificationListener(listener): OnNotification(notificationJson)` | Support's reply: the item, its seq and the person's unread replies, with no reply's text and no agent. |
| `support/notification-status.json` | `Sidecar.Support().AddNotificationListener(listener): OnNotification(notificationJson)` | Support's move: the item fixed in a release, final, with the person's unread replies. |
| `support/state-change.json` | `Sidecar.Support().AddStateListener(listener): OnStateChanged(stateJson)` | A change the state listener hears: State's view, open and reached, beside Settings' view. |
| `support/state-change-unread.json` | `Sidecar.Support().AddStateListener(listener): OnStateChanged(stateJson)` | Both views null, as while the core answers an error for each. |
| `support/message-send-queued.json` | `Sidecar.Support().NewMessage().Send(callback): Result(answerJson, err)` | A message built a piece at a time, its file from the app's storage, queued: the answer the callback hears, Send's. |
| `support/message-send-refused-file.json` | `Sidecar.Support().NewMessage().Send(callback): Result(answerJson, err)` | A second file that would pass ur daemon's request bound: the SDK's own file_refused naming it, sent nowhere, in the shape the daemon answers a refusal. |
| `support/resend-queued.json` | `Sidecar.Support().Resend("<client_ref>")` | A message in the outbox tried again under its client_ref: queued. |
| `support/resend-refused-not-found.json` | `Sidecar.Support().Resend("<client_ref>")` | A message no longer in the outbox: the refusal not_found, no error. |
| `support/erase-record.json` | `Sidecar.Support().EraseRecord("100171")` | A deleted item's record erasure begun: its id, erasing at the planned step, the vault entries it names, and that the team record keeps its row. |
| `support/erase-record-progress.json` | `Sidecar.Support().EraseRecordProgress("<erasure>")` | The erasure done: every entry it named reads erased. |
| `support/erase-record-progress-waiting.json` | `Sidecar.Support().EraseRecordProgress("<erasure>")` | The erasure waiting at the reread step: one entry unread, when it tries again, and why it waits. |
| `disclosures/list.json` | `Sidecar.Disclosures()` | Two disclosures of a version 3 policy in English, neither acknowledged. |
| `disclosures/list-acknowledged.json` | `Sidecar.Disclosures()` | The same list after the person acknowledged engy's disclosure and an Owner acknowledged it for the network. |
| `disclosures/list-policy-changed.json` | `Sidecar.Disclosures()` | The same list after a newer verified policy raised engy's disclosure to version 2 with a new summary: version 1 acknowledged, no longer covered, and the network's acknowledgment no longer standing. |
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
| `listeners/list-lan-devices.json` | `Sidecar.Listeners().List({"include_own_view":false})` | The same list as ur daemon answers a desktop whose discovery views, with the LAN devices the laptop shares (QD-1863): its iPhone at an exposed address and a printer on its subnet. |
| `listeners/plan-rule.json` | `Sidecar.Listeners().PlanRule({"sidecar":"<laptop>","kind":"socket","proto":"tcp","port":3000})` | A planned listeners rule for a blocked socket, who else it opens the socket to, its plan id and end, and that this device may add it. |
| `listeners/plan-rule-unplanned.json` | `Sidecar.Listeners().PlanRule({"sidecar":"<laptop>","kind":"socket","proto":"tcp","port":3000})` | No rule planned, and why: the network has no document. |
| `listeners/add-rule-stale.json` | `Sidecar.Listeners().AddRule("<plan>")` | An add of a plan never made, or one lapsed: stale, an answer and not an error. |
| `team/state-team-admin.json` | `Sidecar.Team().State()` | A team network read with the person's sign-in, the person an Admin: two members, one removal the config still owes, a device, two auth keys, an OAuth client, a verified domain and the zone. |
| `team/state-no-credential.json` | `Sidecar.Team().State()` | No network credential: nothing read, the network part named unavailable with the credential code. |
| `team/invite-refused-credential.json` | `Sidecar.Team().Invite({"email":"priya@team-test.example"})` | An action without a network credential: ok false with the credential code, no error. |
| `models/catalog-device.json` | `Sidecar.Models().Catalog()` | The in-process device's last 30 days of cache reads and writes beside the model catalog. |
| `models/catalog.json` | `Sidecar.Models().Catalog()` | A local model, a TEE model and one web search row, from the daemon's listing. |
| `models/picker.json` | `Sidecar.Models().Picker("files", true)` | The local worker selected for Files and data, with its task tag and a remote row disabled by team policy. |
| `models/recommended.json` | `Sidecar.Models().Recommended()` | The local model recommended, with its catalog entry. |
| `models/recommended-none-fits.json` | `Sidecar.Models().Recommended()` | No local model recommended, and the reason none fits. |
| `models/settings.json` | `Sidecar.Models().Settings()` | The person's models key: a default, an allow list, TEE only, the mail sign-in mode, a harness's tiers and an agent label's model. |
| `harness/agents.json` | `Sidecar.Harness().Agents()` | One idle agent the daemon started, as the remote backend lists it (a list: its items carry no context figures on this backend). |
| `harness/runs-with-tree.json` | `Sidecar.Harness().Runs({"run":"<run>","tree":true})` | One run continuing another, its bytes by nodes and blobs, the totals by agent, the member cap's warning and the run's tree. |
| `calendar/links.json` | `Sidecar.Calendar().Links()` | An ics link by its host alone and a writable default CalDAV link (a list). |
| `calendar/links-for-member-refused.json` | `Sidecar.Calendar().LinksForMember("<member>")` | The native member-bound read without an admission: the refusal with its code, no error. |
| `calendar/list.json` | `Sidecar.Calendar().List({"start":"2026-12-15","end":"2026-12-22","calendar":"personal"})` | A week of one calendar with one event. |
| `calendar/list-refused-no-link.json` | `Sidecar.Calendar().List({"start":"2026-12-15","end":"2026-12-22"})` | No calendar linked: the refusal with its code, no error. |
| `compute/balance.json` | `Sidecar.Compute().Balance()` | An active account's balance, held credit apart, its separate storage and enclave reserves and the date credits expire, the indexer's days left, where the person may not buy and sales are open. |
| `compute/balance-refused.json` | `Sidecar.Compute().Balance()` | The api refused with a code: the refusal with its code and wait, no error. |
| `compute/tiers-member.json` | `Sidecar.Compute().Tiers()` | All six plans and credit ranges for a member who can request a plan and cannot buy one. |
| `compute/tiers-owner.json` | `Sidecar.Compute().Tiers()` | Active Compute Mini with a monthly Play subscription, verified cpu-1 sellers and pay as you go at its monthly cap. |
| `compute/upgrade-cap.json` | `Sidecar.Compute().Upsell({"action":"enclave","reason":"balance","can_link":true})` | The next plan for an enclave that cannot reserve its month and a link to raise the monthly cap. |
| `compute/storage-estimate.json` | `Sidecar.Compute().StorageEstimate(40000000000)` | The retention reserve and monthly cost before adding 40 GB. |
| `compute/suggestions-first.json` | `Sidecar.Compute().Suggestions("")` | The first screens before the person did anything: Set up Burner, then Try Bot on this device, with no plan or price. |
| `compute/suggestions-compute.json` | `Sidecar.Compute().Suggestions({"burner_used":true})` | Once Burner or Bot was used: the third card alone, with the action whose sheet Upsell chooses. |
| `compute/ask-admin.json` | `Sidecar.Compute().Upsell("model")` | A member who needs a remote model can request Compute Pro. |
| `compute/terms.json` | `Sidecar.Compute().Terms()` | The web search clause published at version 3 and accepted at version 2 by one member. |
| `compute/spend-by-member.json` | `Sidecar.Compute().Spend({"by":"member"})` | The spend view by member over a three-day window: an inference line with its member's row named and a search line with a refund, the holds apart, the window's bounds and the services without charge. |
| `compute/charges.json` | `Sidecar.Compute().Charges({"cursor":"page-2"})` | A page of an agent's inference charge and a search charge, each id named, and the next page's cursor. |
| `programs/list-status.json` | `Sidecar.Programs().List({"status":true})` | Four programs on fixed sources, each row with its status object: one running, a favorite with no run, one idle on another device, one stopped. |
| `programs/status-working.json` | `Sidecar.Programs().Status(...)` | A running program's v1 status: its entry's plan of two steps, working, one approval waiting. |
| `programs/status-no-runs.json` | `Sidecar.Programs().Status(...)` | A program with no run seen: `"run": null`. |
| `programs/status-idle-elsewhere.json` | `Sidecar.Programs().Status(...)` | A program whose entry runs on another device, idle for five minutes, with no plan. |
| `programs/status-stopped.json` | `Sidecar.Programs().Status(...)` | A program whose last run was stopped at 12 of 20 steps. |
| `cloud/clouds.json` | `Sidecar.CloudSetup().Clouds(callback)` | The offers of the local wizard over the root's GCP and AWS adapters in a build that names what a plain machine needs in both clouds, as the callback's Data holds them: each cloud with its kinds, the regions of each kind, its shapes, whether its adapter signs in on this device, and whether an indexer there may become the network's store. |
| `cloud/clouds-none.json` | `Sidecar.CloudSetup().Clouds(callback)` | No cloud offered: a build that names no sign-in client, image or template yet, or a device with no cloud adapter registered. An empty list, never null. |
| `views/list_steps.json` | `GetSnapshotSince(version)` of a controller with a windowed list | One holder that reads once after each step: a page older, rows let go past the limit, back to the newest, a text that grows, one replaced, rows changed, removed and added, and everything read again. Each step has the rows and texts the list then holds. ur.io's page applies them (`mmm`, `ur.io/react/tests/sidecar`). |
| `views/web_shell.json` | `GetSnapshot()` of `Api.OpenSidecarShellViewController()` and `Api.OpenSidecarAccountRowsViewController("web")` | What ur.io's page gets, by name: the shell closed and open, and Account's rows while the network's place loads, with it, and with Beta. ur.io's page tests and captures draw them (`mmm`, `ur.io/react/tests/sidecar`). |

`TestAppSupportStateGolden` calls the SDK on a synthetic local Sidecar. It checks the full JSON answer and verifies
that a Sidecar without a backend returns the Support error with an empty answer.

The mail half (sdk-ui-goldens-mail, AN-4's first half: Book, Inbox, Support and Disclosures) lives in
`sidecar_app_goldens_test.go`. `TestAppBookGoldens`, `TestAppBookActionGoldens`, `TestAppBookRotationGoldens` and
`TestAppBookPasskeyGoldens` read Book, and `TestAppInboxGoldens` and `TestAppInboxUnsubscribeGoldens` read Inbox, over
the mail tests' scripted backends (the rotation, passkey and unsubscribe tests' among them): both are the SDK's own view
controllers, which answer the same JSON on the local core and through ur daemon. `TestAppBookPasswordGoldens` draws a
password on a consented local book, since the generator runs only there, and writes `<drawn>` for the random password
after checking it against the policy. `TestAppSupportGoldens`, `TestAppSupportMessageGoldens` and
`TestAppSupportResendAndEraseGoldens` call Support's remote backend over a daemon answering the core's own types (the
local core answers the same types), each refusal made by the core's own `SendAnswer`, and read the release gate's
refusal on a real local core; a support message's Send is read as its callback hears it. `TestAppDisclosuresGoldens`
lists Disclosures on the remote backend over the daemon's registry and a synthetic policy, then again after a newer
policy. Each also checks that a request that does not parse, a Sidecar with no core, or a device with no verified
policy answers an error and no JSON.

`TestAppMailGoldensListed` checks that every case of the mail half exists and is named here with its call, that the
mail surfaces' folders hold nothing else, and that every file this table names exists.
`TestAppMailGoldensFailPlantedChanges` plants a field that changes type, is renamed, moves or is dropped in each mail
golden and checks that the comparison fails. `TestAppMailGoldensHoldNoSecret` checks that no mail golden holds a token,
a key block, a TOTP secret, an address outside the synthetic ranges, a mail address outside an example domain, or a URL
outside an example host or `ur://`. `book/entry.json` and `book/entry-passkey.json` carry a password and notes by
design: they are synthetic text. The passkey goldens' byte fields are base64url of synthetic text, never a key.

Of the mail half, only Support's state and its conversation page carry `"v"` today. The other object answers gain
`"v": 1` in their own types (the core's, so ur daemon writes it too, or the SDK's own struct) in QD-1846's follow-up,
with their goldens regenerated in the same change. The tracks that changed these surfaces (sdk-ui-mail-unsubscribe,
sdk-ui-support-files, sdk-ui-disclosures, sdk-ui-mail-passkeys, sdk-ui-mail-rotate) have landed.

Calls of the mail half with no golden, and why: Book's and Inbox's listeners (`OnBookChanged`, `OnInboxChanged`) and
`DisclosuresChanged` carry no value; Support's `Delete`, `Discard`, `SetSettings` and `MarkRead`, and the Disclosures'
acts (`AckDisclosure`, `AckDisclosureShown`, `OpenDisclosure`, `OpenDisclosureShown`, `AckNetworkDisclosure`,
`RemoveNetworkDisclosure`) answer an error alone; `Unread` answers a count; `Wake` answers a `SidecarResult`, and
`NetworkDisclosures`, `OpenNetworkDisclosureReview` and `OpenPersonalDisclosureReview` bound types, not JSON; a
message's `AddFile` and `SetFileRoot` refuse with an error. Support's `Logs({"entry":...})`, a follow-up's bundle,
answers the shape `support/logs.json` pins.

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
tests hold those paths. `TestAppListenersLanDevicesGolden` checks that the phone's local list carries no `lan_devices`,
that ur daemon's registered `listeners.view` joins a bound discovery source into the laptop's row alone (never this
device's or a suspended device's), and takes the golden from the core's own types, since discovery's watch needs two
daemons' components, which the root's `listeners_lan_devices_test.go` builds.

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

- Listeners' device roles: no SDK call answers them yet (they wait on DESIGN-UI TM5 to TM7). `lan_devices` comes only
  from ur daemon's discovery (QD-1863), so the local backend, a phone's, never carries it.
- Storage and Enclaves: no SDK call answers them yet, so no golden is made up for them. Programs' List with status
  and Status have goldens (above); its Show, Items and the sheets' pairs do not yet.
- Calls whose answers have no golden yet: Team's other actions, Harness's Work, Items, PrunePlan and history,
  Calendar's CheckLink and LinksToReplace, Models' Pulls, RemoteHarnesses, Agents' Broadcast (Send's shape), and
  Compute's Redeem, RaiseBudget and StorePurchase. Compute's Checkout answers a url, not JSON.

## Regenerating

Regenerate a fixture from the SDK root after an intentional contract change, then read the diff.

```sh
go test . -run '^(TestAppBookGoldens|TestAppBookActionGoldens|TestAppBookRotationGoldens|TestAppBookPasskeyGoldens|TestAppBookPasswordGoldens|TestAppInboxGoldens|TestAppInboxUnsubscribeGoldens)$' -args -update-app-goldens
go test . -run '^(TestAppSupportGoldens|TestAppSupportMessageGoldens|TestAppSupportResendAndEraseGoldens|TestAppDisclosuresGoldens)$' -args -update-app-goldens
go test . -run '^TestAppListenersListGolden$' -args -update-app-goldens
go test . -run '^TestAppSupportStateGolden$' -args -update-app-goldens
go test . -run '^(TestAppTeamStateGolden|TestAppTeamRefusalGoldens|TestAppModelsGoldens|TestAppHarnessGoldens|TestAppCalendarGoldens|TestAppComputeGoldens)$' -args -update-app-goldens
go test . -run '^(TestAppAgentsGoldens|TestAppComputeSpendGoldens|TestAppListenersOtherDevicesGoldens|TestAppListenersRuleAndSubnetGoldens)$' -args -update-app-goldens
go test . -run '^(TestAppProgramsListGolden|TestAppProgramsStatusGolden)$' -args -update-app-goldens
go test . -run '^TestAppCloudCloudsGolden$' -args -update-app-goldens
```
