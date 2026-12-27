//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

// The signed-in web app's views over the enrolled member device. No
// operation takes a network, repo, device, credential, proof or recipient
// authority. A quick burner and the extension have no such component.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"github.com/urnetwork/sidecar"
)

// The fields the enrolled frame may supply in addition to id and op.
var pageViewFields = map[string][]string{
	"app_runs_offers": nil,
	"app_runs_list":   nil,
	"app_runs_start":  {"view_id", "offer", "text", "when_busy", "disclosure", "version", "confirmed"},
	"app_runs_steer":  {"view_id", "run", "text", "when_busy", "confirmed"},
	"app_runs_stop":   {"view_id", "run", "confirmed"},
	"app_runs_answer": {"view_id", "run", "prompt", "decision", "confirmed"},
	"app_storage":     nil,
	// what other people left in this browser
	"app_storage_left": nil,
	"app_sessions":     {"query"},
	"app_threads":      nil,
	"app_inboxes":      nil,
	"app_messages":     {"folder", "address", "category", "cursor"},
	"app_search":       {"query"},
	"app_read":         {"message"},
	"app_compose":      {"from", "to", "subject", "text", "confirmed"},
}

// A refusal tells the frame nothing about a missing component or a changed member.
var errPageView = errors.New("unavailable member view")

// Claim only this component’s operations on the enrolled page.
func init() {
	registerPageComponent(&pageComponentRegistration{
		name: "member_views",
		operations: func(op string) bool {
			_, ok := pageViewFields[op]
			return ok
		},
		start: startPageViews,
	})
}

// The local mailbox operations used by the enrolled frame.
type pageViewMail interface {
	Unread(context.Context) (*sidecar.MailInboxUnread, error)
	BurnerCategories(context.Context) (map[string]string, error)
	ListSelected(context.Context, *sidecar.MailInboxSelect, *sidecar.MailListArgs) (*sidecar.MailInboxPage, error)
	ReadMessage(context.Context, sidecar.MailMessageRef) (*sidecar.MailInboxRead, error)
	Search(context.Context, *sidecar.MailSearchArgs) (*sidecar.SearchStream, error)
	SubmitSend(context.Context, *sidecar.MailSendArgs) (*sidecar.MailSendResult, error)
}

// Each operation borrows live state for one request.
type pageViews struct {
	runs    *pageAttachedRuns
	member  func(write bool) (sidecar.Id, error)
	storage func() *sidecar.SidecarStorageState
	// what other people left in this browser
	left func() (*pageLeftStorages, error)
	// how many of the person's chats' words this browser still holds alone; nil in a test that asks nothing
	unsent func() (int, error)
	// how this browser joins its network's store, and whether it granted this origin's storage persistence; nil in a
	// test that asks neither
	joins     func() *sidecar.StorageJoinStatus
	persisted func() bool
	mail      func() (pageViewMail, error)
	sessions  func(context.Context, sidecar.Id, string) (*pageSessionList, error)
	threads   func(context.Context) (*sidecar.ThreadReview, error)
}

// The admitted member this browser is a device of, as its config says now, and with write one whose device may write.
func (self *pageNetwork) viewMember(write bool) (sidecar.Id, error) {
	if err := self.Ready(self.ctx); err != nil {
		return sidecar.Id{}, err
	}
	replica, _, err := self.standingReplica()
	if err != nil {
		return sidecar.Id{}, err
	}
	own := self.admittedMember(replica.State())
	if own == nil || (write && !pageActsAsMember(own)) {
		return sidecar.Id{}, errPageView
	}
	return own.MemberId, nil
}

// Open only on a member device and check the admitted member again on use.
func startPageViews(network *pageNetwork) (pageComponent, error) {
	if network == nil || network.ctx == nil || network.local == nil || network.ephemeral || !network.memberDevice {
		return nil, errPageView
	}
	return &pageViews{
		runs:    newPageAttachedRuns(network),
		member:  network.viewMember,
		storage: network.local.StorageStatus,
		left: func() (*pageLeftStorages, error) {
			instance := sidecar.SidecarInstanceForMember(network.networkId, network.memberId)
			return newOpfsFs(instance, defaultOpfsSettings()).LeftStorages()
		},
		unsent: func() (int, error) {
			record, err := network.local.Record()
			if err != nil {
				return 0, err
			}
			return record.UnsentBodyCount()
		},
		joins:     network.local.StoreJoinStatus,
		persisted: pageStoragePersisted,
		mail: func() (pageViewMail, error) {
			return network.local.StartMail()
		},
		sessions: func(ctx context.Context, member sidecar.Id, query string) (*pageSessionList, error) {
			if query != "" {
				harness, err := network.local.Harness()
				if err != nil || harness == nil {
					return nil, errPageView
				}
				reply, err := network.local.SearchSessionsForMember(ctx, network.networkId, member, harness, query)
				if err != nil {
					return nil, errPageView
				}
				return decodePageSessions(reply)
			}
			storage, err := network.local.SessionStorage()
			if err != nil {
				return nil, err
			}
			// T9 lists the member's own run headers, never session bodies.
			view, err := storage.Sizes(ctx, &sidecar.SessionSizesFilter{})
			if err != nil || view == nil {
				return nil, errPageView
			}
			replica, _, err := network.standingReplica()
			if err != nil {
				return nil, err
			}
			vault, ok := sidecar.NewRecordAuthView(replica.State()).Vault(member)
			if !ok || vault != view.LogId || !network.recordReadable(vault) {
				return nil, errPageView
			}
			rows := &pageSessionList{Runs: make([]pageSessionRow, 0, len(view.Runs))}
			for _, entry := range view.Runs {
				if entry == nil || entry.RunId == (sidecar.Id{}) {
					return nil, errPageView
				}
				rows.Runs = append(rows.Runs, pageSessionRow{Run: entry.RunId, Label: entry.AgentLabel, Model: entry.Model, Last: entry.LastMillis, Open: entry.Open})
			}
			return rows, nil
		},
		// the records this device already holds: no other device and no repository is asked
		threads: func(ctx context.Context) (*sidecar.ThreadReview, error) {
			harness, err := network.local.Harness()
			if err != nil {
				return nil, err
			}
			return harness.ThreadReview(ctx)
		},
	}, nil
}

// The only T9 fields the enrolled frame can receive. Reject a raw native
// result, even one with empty trees or unsearched identifiers.
type pageSessionRow struct {
	Run   sidecar.Id `json:"run"`
	Label string     `json:"agent_label,omitempty"`
	Model string     `json:"model,omitempty"`
	Last  int64      `json:"last_millis"`
	Open  bool       `json:"open,omitempty"`
}

// The frame learns whether the search was incomplete without any missing identifiers.
type pageSessionList struct {
	Runs       []pageSessionRow `json:"runs"`
	Incomplete bool             `json:"incomplete"`
}

// Refuse unexpected fields, partial rows and additional objects.
func decodePageSessions(raw string) (*pageSessionList, error) {
	var rows pageSessionList
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&rows) != nil || rows.Runs == nil || decoder.Decode(new(any)) != io.EOF {
		return nil, errPageView
	}
	for _, entry := range rows.Runs {
		if entry.Run == (sidecar.Id{}) {
			return nil, errPageView
		}
	}
	return &rows, nil
}

// The network owns the underlying components and closes them once.
func (self *pageViews) Close() {
	if self.runs != nil {
		self.runs.close()
	}
}

// A successful view or a short refusal under the original request id.
type pageViewReply struct {
	Id   string `json:"id"`
	Ok   bool   `json:"ok"`
	Code string `json:"code,omitempty"`
	View any    `json:"view,omitempty"`
}

// Recheck membership before delivering the local result to the frame.
func (self *pageViews) HandleJson(ctx context.Context, raw []byte) []byte {
	args, valid := parsePageView(raw)
	reply := &pageViewReply{Id: args["id"], Code: "invalid_request"}
	if valid {
		reply.Code = "unavailable"
		attached := strings.HasPrefix(args["op"], "app_runs_")
		write := args["op"] == "app_compose" || attached
		member, err := self.member(write)
		if attached && self.runs != nil && (err != nil || member == (sidecar.Id{})) {
			self.runs.close()
		}
		if err == nil && member != (sidecar.Id{}) && ctx.Err() == nil {
			view, err := self.view(ctx, member, args)
			if err == nil && ctx.Err() == nil {
				if current, err := self.member(write); err == nil && current == member && (!attached || self.runs.admitted(member)) {
					reply.Ok, reply.Code, reply.View = true, "", view
				} else if attached {
					self.runs.close()
				}
			}
		}
	}
	encoded, err := json.Marshal(reply)
	if err != nil {
		encoded, _ = json.Marshal(&pageViewReply{Id: reply.Id, Code: "unavailable"})
	}
	return encoded
}

// Match the frame's exact keys again, including case. Reject duplicate
// members, nested data and trailing objects before invoking a component.
func parsePageView(raw []byte) (map[string]string, bool) {
	return parsePageFields(raw, pageViewFields)
}

// parsePageView's checks over another part's operations and their fields.
func parsePageFields(raw []byte, operations map[string][]string) (map[string]string, bool) {
	if len(raw) > 2*1024*1024 {
		return nil, false
	}
	args := map[string]string{}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if first, err := decoder.Token(); err != nil || first != json.Delim('{') {
		return nil, false
	}
	for decoder.More() {
		token, err := decoder.Token()
		key, ok := token.(string)
		if _, exists := args[key]; !ok || err != nil || exists {
			return nil, false
		}
		value, err := decoder.Token()
		if err != nil {
			return nil, false
		}
		if key == "confirmed" && value == true {
			args[key] = "yes"
			continue
		}
		text, ok := value.(string)
		if !ok || key == "confirmed" || len(text) > 256*1024 || key != "text" && len(text) > 16*1024 {
			return nil, false
		}
		args[key] = text
	}
	if end, err := decoder.Token(); err != nil || end != json.Delim('}') || !pageRequestIdReadable(args["id"]) {
		return nil, false
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, false
	}
	fields, ok := operations[args["op"]]
	if !ok {
		return args, false
	}
	allowed := map[string]bool{"id": true, "op": true}
	for _, field := range fields {
		allowed[field] = true
	}
	for key := range args {
		if !allowed[key] {
			return args, false
		}
	}
	return args, true
}

// Dispatch an admitted request without passing component errors to the caller.
func (self *pageViews) view(ctx context.Context, member sidecar.Id, args map[string]string) (any, error) {
	if strings.HasPrefix(args["op"], "app_runs_") {
		if self.runs == nil {
			return nil, errPageView
		}
		return self.runs.view(ctx, member, args)
	}
	switch args["op"] {
	case "app_storage":
		status := self.storage()
		if status == nil {
			return nil, errPageView
		}
		// Account names and the holder's identity stay at the key origin.
		view := map[string]any{"mode": status.Mode, "stored": status.StoreBytes, "cached": status.CacheBytes,
			"queued": status.Queued, "reachable": status.HolderReachable, "local": status.HolderThis,
			"full": status.Full, "clearable": status.Clearable, "backup": status.Backup, "migration": status.Migration,
			"migrations": status.Migrations, "migration_bytes": status.MigrationBytes,
			"cap": status.CapBytes, "cache_cap": status.CacheCapBytes, "disk": status.DiskBytes, "free": status.FreeBytes}
		if status.Clearable && self.persisted != nil {
			view["persisted"] = self.persisted()
		}
		if self.unsent != nil {
			// words this browser alone holds wait as its queued changes do: until they are out, the storage line says so
			unsent, err := self.unsent()
			if err != nil {
				return nil, errPageView
			}
			view["queued"] = status.Queued + unsent
		}
		if self.joins != nil {
			view["join"] = pageJoinViewOf(self.joins())
		}
		return view, nil
	case "app_storage_left":
		left, err := self.left()
		if err != nil {
			return nil, errPageView
		}
		return left, nil
	case "app_sessions":
		query := strings.TrimSpace(args["query"])
		if _, explicit := args["query"]; explicit && query == "" {
			return nil, errPageView
		}
		result, err := self.sessions(ctx, member, query)
		if err != nil || result == nil {
			return nil, errPageView
		}
		return result, nil
	case "app_threads":
		review, err := self.threads(ctx)
		if err != nil {
			return nil, errPageView
		}
		return pageThreadsOf(review)
	}
	mail, err := self.mail()
	if err != nil || mail == nil {
		return nil, errPageView
	}
	switch args["op"] {
	case "app_inboxes":
		counts, err := mail.Unread(ctx)
		if err != nil || counts == nil {
			return nil, errPageView
		}
		categories, err := mail.BurnerCategories(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"addresses": counts.Addresses, "burners": counts.Burners,
			"categories": categories, "unread": counts.Inboxes, "complete": counts.Complete}, nil
	case "app_messages":
		return pageMessages(ctx, mail, args)
	case "app_read":
		ref, err := sidecar.ParseMailMessageRef(args["message"])
		if err != nil {
			return nil, err
		}
		message, err := mail.ReadMessage(ctx, ref)
		if err != nil || message == nil {
			return nil, errPageView
		}
		return map[string]any{"id": message.Id, "subject": message.Subject, "from": message.From, "text": message.Text,
			"address": message.Address, "time": message.TimeMillis, "tls": message.TlsStatement}, nil
	case "app_search":
		return pageSearch(ctx, mail, strings.TrimSpace(args["query"]))
	case "app_compose":
		if args["confirmed"] != "yes" || args["from"] == "" || args["to"] == "" ||
			strings.ContainsAny(args["from"]+args["to"]+args["subject"], "\r\n") ||
			strings.TrimSpace(args["text"]) == "" {
			return nil, errPageView
		}
		// A single recipient. The existing mail gate determines whether the
		// operation needs an approval. No decision or proof is accepted here.
		result, err := mail.SubmitSend(ctx, &sidecar.MailSendArgs{From: args["from"],
			To: []string{args["to"]}, Subject: args["subject"], Text: args["text"]})
		if err != nil || result == nil || len(result.Recipients) != 1 || result.Recipients[0] == nil {
			return nil, errPageView
		}
		return map[string]any{"outcome": result.Recipients[0].Outcome}, nil
	}
	return nil, errPageView
}

// List one local page under the selected inbox, address or burner category.
func pageMessages(ctx context.Context, mail pageViewMail, args map[string]string) (any, error) {
	folder, err := sidecar.ParseMailFolder(args["folder"], "")
	if err != nil {
		return nil, err
	}
	list := &sidecar.MailListArgs{Folder: folder, Limit: 40}
	if after := args["cursor"]; after != "" {
		list.After, err = sidecar.ParseMailListCursor(after)
		if err != nil {
			return nil, err
		}
	}
	selectMail := &sidecar.MailInboxSelect{}
	address, category := args["address"], args["category"]
	switch {
	case address != "" && category != "":
		return nil, errPageView
	case address != "":
		selectMail.Addresses = []string{address}
	case category != "":
		categories, err := mail.BurnerCategories(ctx)
		if err != nil {
			return nil, err
		}
		for label, group := range categories {
			if group == category && label != category {
				selectMail.BurnerLabels = append(selectMail.BurnerLabels, label)
			}
		}
		selectMail.BurnerLabels = append(selectMail.BurnerLabels, category)
	case folder == sidecar.MailFolderInbox:
		selectMail.Inboxes = true
	}
	page, err := mail.ListSelected(ctx, selectMail, list)
	if err != nil || page == nil {
		return nil, errPageView
	}
	rows := []map[string]any{}
	for _, message := range page.Messages {
		if message != nil {
			rows = append(rows, map[string]any{"id": message.Id, "from": message.From, "subject": message.Subject,
				"snippet": message.Snippet, "seen": message.Seen, "time": message.TimeMillis, "category": message.CategoryLabel})
		}
	}
	// what has arrived and is not let in yet, on the first page alone: it opens nothing, so its row says no text
	waiting := []map[string]any{}
	for _, message := range page.Waiting {
		if message != nil {
			waiting = append(waiting, map[string]any{"id": message.Id, "from": message.From, "subject": message.Subject,
				"time": message.TimeMillis, "category": message.CategoryLabel})
		}
	}
	return map[string]any{"messages": rows, "cursor": page.NextCursor, "unreadable": page.Unreadable,
		"waiting": waiting, "waiting_more": page.WaitingMore}, nil
}

// Search the member's local index only. Do not open any message to fill a
// search row. Reopening takes an explicit app_read and rechecks admission.
func pageSearch(ctx context.Context, mail pageViewMail, text string) (any, error) {
	if text == "" {
		return nil, errPageView
	}
	stream, err := mail.Search(ctx, &sidecar.MailSearchArgs{Text: text, PageSize: 40})
	if err != nil || stream == nil {
		return nil, errPageView
	}
	defer stream.Close()
	page, progress, done, err := stream.Next()
	if err != nil {
		return nil, err
	}
	rows := []map[string]any{}
	for _, hit := range page {
		if hit.Withheld || hit.DocKind != int(sidecar.IndexDocMail) {
			continue
		}
		month, id, ok := sidecar.ParseMailMessagePath(hit.Path)
		if ok {
			ref := sidecar.MailMessageRef{Month: month, Id: id}
			rows = append(rows, map[string]any{"id": ref.String(), "snippet": hit.Snippet})
		}
	}
	return map[string]any{"messages": rows, "incomplete": !done || progress.Uncovered > 0 || progress.LeftOut != nil}, nil
}
