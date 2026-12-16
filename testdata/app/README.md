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
| `inbox/state.json` | `Sidecar.GetMail().Inbox().State()` | Unread counts: one id address, one burner, the All inboxes count and the newest message. |
| `inbox/state-unavailable.json` | `Sidecar.GetMail().Inbox().State()` | The counts unreadable: empty lists and the unread part named unavailable with its code. |
| `inbox/list.json` | `Sidecar.GetMail().Inbox().List({"inboxes":true,"limit":2})` | A page of All inboxes: an id address's message with its sign-in code and a burner's message the filter called spam, and the next page's cursor. |
| `inbox/list-empty.json` | `Sidecar.GetMail().Inbox().List({"folder":"archive"})` | An empty folder: an empty messages list, never null, and no cursor. |
| `inbox/read.json` | `Sidecar.GetMail().Inbox().Read("<message>")` | One message read: its header, its text alone, an attachment as a ur:// link, the label's statement and the reply address. |
| `inbox/read-refused-invalid.json` | `Sidecar.GetMail().Inbox().Read("202611")` | An id out of shape: ok false with MAIL_INVALID and its message, no error. |
| `inbox/flag.json` | `Sidecar.GetMail().Inbox().Flag({"ids":["<message>","<message>"],"verdict":"not_spam","seen":true})` | Two messages flagged, the filter taught by both. |
| `inbox/status.json` | `Sidecar.GetMail().Inbox().Status()` | Mail on, this device receiving, and no mail indexer, with the prompt. |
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
| `disclosures/list.json` | `Sidecar.Disclosures()` | Two disclosures of a version 3 policy in English, neither acknowledged. |
| `disclosures/list-acknowledged.json` | `Sidecar.Disclosures()` | The same list after the person acknowledged engy's disclosure and an Owner acknowledged it for the network. |
| `listeners/list-this-device.json` | `Sidecar.Listeners().List({"include_own_view":false})` | Acknowledged disclosure and one configured device with no published entries. |
| `support/state-release-off.json` | `Sidecar.Support().State()` | Local Support readiness with the release gate off. |

`TestAppSupportStateGolden` calls the SDK on a synthetic local Sidecar. It checks the full JSON answer and verifies
that a Sidecar without a backend returns the Support error with an empty answer.

The mail half (sdk-ui-goldens-mail, AN-4's first half: Book, Inbox, Support and Disclosures) lives in
`sidecar_app_goldens_test.go`. `TestAppBookGoldens` and `TestAppBookActionGoldens` read Book, and `TestAppInboxGoldens`
reads Inbox, over the mail tests' scripted backend: both are the SDK's own view controllers, which answer the same JSON
on the local core and through ur daemon. `TestAppSupportGoldens` calls Support's remote backend over a daemon answering
the core's own types (the local core answers the same types), each Send refusal made by the core's own `SendAnswer`,
and reads the release gate's refusal on a real local core. `TestAppDisclosuresGoldens` lists Disclosures on the remote
backend over the daemon's registry and a synthetic policy. Each also checks that a request that does not parse, a
Sidecar with no core, or a device with no verified policy answers an error and no JSON.

`TestAppMailGoldensListed` checks that every case of the mail half exists and is named here with its call, that the
mail surfaces' folders hold nothing else, and that every file this table names exists.
`TestAppMailGoldensFailPlantedChanges` plants a field that changes type, is renamed, moves or is dropped in each mail
golden and checks that the comparison fails. `TestAppMailGoldensHoldNoSecret` checks that no mail golden holds a token,
a key block, a TOTP secret, an address outside the synthetic ranges, a mail address outside an example domain, or a URL
outside an example host or `ur://`. `book/entry.json` carries a password and notes by design: they are synthetic text.

Of the mail half, only Support's state and its conversation page carry `"v"` today. The other answers gain `"v": 1` in
their own types (the core's, so ur daemon writes it too, or the SDK's own struct) once the tracks that change their
surfaces have landed, with their goldens regenerated in the same change (QD-1846).

Not here yet, because the tracks that add them have not landed: Inbox's `Unsubscribe` (sdk-ui-mail-unsubscribe),
Support's `NewMessage` and its message's `Send` callback (sdk-ui-support-files), and the Disclosures' policy change
(sdk-ui-disclosures). Their goldens come with this track once those land. The Disclosures' shown acts
(`AckDisclosureShown`, `OpenDisclosureShown`), Support's `Delete`, `SetSettings` and `MarkRead` answer an error alone,
`Unread` a count and `DisclosuresChanged` no value, so they have no golden.

`TestAppListenersListGolden` compares the local SDK response with the same component's response through the daemon's
`listeners.view` method. Invalid list options return an SDK error with an empty answer.

Regenerate the fixture from the SDK root after an intentional contract change.

```sh
go test . -run '^(TestAppBookGoldens|TestAppBookActionGoldens|TestAppInboxGoldens|TestAppSupportGoldens|TestAppDisclosuresGoldens)$' -args -update-app-goldens
go test . -run '^TestAppListenersListGolden$' -args -update-app-goldens
go test . -run '^TestAppSupportStateGolden$' -args -update-app-goldens
```
