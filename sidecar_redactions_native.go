//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

// Both backends use the same list operations. A paired desktop confirms only
// changes and discards a reply if the network or owner changed during a call.
package sdk

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"

	"github.com/urnetwork/sidecar"
)

// The masked entries and open questions, with the current rules version.
func (self *SidecarRedactions) List() (string, error) {
	return self.call(sidecar.RedactionsDaemonMethodList, nil, nil, "")
}

// Checks the selected text without recording a decision. The caller owns value.
func (self *SidecarRedactions) Preview(value []byte) (string, error) {
	return self.call(sidecar.RedactionsDaemonMethodPreview, value, nil, "")
}

// Adds the selected text after the person confirms the preview in the app.
func (self *SidecarRedactions) Redact(value []byte) (string, error) {
	return self.call(sidecar.RedactionsDaemonMethodRedact, value, nil, "")
}

// Text the app drew before a redaction, as it may draw it now: the app sends each text it holds of a run when the
// run's redaction event reaches its listener, and draws the answer in its place. Nothing is recorded.
func (self *SidecarRedactions) Display(text string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		if text == "" {
			return "", nil
		}
		encoded, err := self.call(sidecar.RedactionsDaemonMethodDisplay, []byte(text), nil, "")
		if err != nil {
			return "", err
		}
		display := &sidecar.RedactionDisplay{}
		if err := json.Unmarshal([]byte(encoded), display); err != nil {
			return "", err
		}
		return display.Text, nil
	})
}

// The person's answers on a run card, as a json array of entry_id and answer.
func (self *SidecarRedactions) Decide(decisionsJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		var decisions []*sidecar.RedactionDecision
		if json.Unmarshal([]byte(decisionsJson), &decisions) != nil || len(decisions) == 0 {
			return "", sidecar.ErrRedactionAnswer
		}
		for _, decision := range decisions {
			if decision == nil || decision.EntryId == "" || (decision.Answer != sidecar.RedactionAnswerRedact && decision.Answer != sidecar.RedactionAnswerKeep) {
				return "", sidecar.ErrRedactionAnswer
			}
		}
		return self.call(sidecar.RedactionsDaemonMethodDecide, nil, decisions, "")
	})
}

// The files attached harnesses keep themselves on this device that hold a value of the redacted entries named, a json
// array of ids, each with what a "Redact there too" beside it would do. A redaction's own answer has the first of them;
// call this until checked is true or remaining no longer falls. Nothing is changed.
func (self *SidecarRedactions) Stores(entryIdsJson string) (string, error) {
	return self.stores(sidecar.RedactionsDaemonMethodStores, entryIdsJson, "")
}

// The person's answer for the stores named, a json array of ids from Stores or a redaction's answer, for these entries
// this once: each is rewritten in place, or waits until its harness's session ends. The list then says which.
func (self *SidecarRedactions) RedactStores(entryIdsJson string, storeIdsJson string) (string, error) {
	return self.stores(sidecar.RedactionsDaemonMethodStoresRedact, entryIdsJson, storeIdsJson)
}

// One call about harnesses' own files. storeIdsJson is read for an answer alone.
func (self *SidecarRedactions) stores(method string, entryIdsJson string, storeIdsJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		answer := method == sidecar.RedactionsDaemonMethodStoresRedact
		var entryIds, storeIds []string
		if json.Unmarshal([]byte(entryIdsJson), &entryIds) != nil || len(entryIds) == 0 || slices.Contains(entryIds, "") ||
			answer && (json.Unmarshal([]byte(storeIdsJson), &storeIds) != nil || len(storeIds) == 0 || slices.Contains(storeIds, "")) {
			return "", sidecar.ErrRedactionAnswer
		}
		if !self.available() {
			return "", sidecar.ErrSidecarClosed
		}
		var view *sidecar.RedactionStoresView
		var err error
		switch {
		case self.args.local != nil && answer:
			view, err = self.args.local.RedactStores(self.ctx, entryIds, storeIds)
		case self.args.local != nil:
			view, err = self.args.local.RedactionStores(self.ctx, entryIds)
		case self.args.remote != nil:
			remote := self.args.remote
			scope := sidecarAutoApprovalsRemoteScopeOf(remote)
			if scope.closed {
				return "", sidecar.ErrSidecarClosed
			}
			if scope.network == "" {
				return "", errors.New("redactions require a paired network")
			}
			var params any = &sidecar.RedactionsStoresParams{Network: scope.network, EntryIds: entryIds}
			if answer {
				params = &sidecar.RedactionsStoresRedactParams{Network: scope.network, EntryIds: entryIds, StoreIds: storeIds}
			}
			view = &sidecar.RedactionStoresView{}
			err = remote.call(self.ctx, method, params, answer, view)
			if err == nil && scope != sidecarAutoApprovalsRemoteScopeOf(remote) {
				return "", sidecar.ErrSidecarClosed
			}
		default:
			return "", ErrSidecarComputeNotBuilt
		}
		if err != nil {
			return "", err
		}
		if !self.available() {
			return "", sidecar.ErrSidecarClosed
		}
		data, err := json.Marshal(view)
		return string(data), err
	})
}

// Drops one open question, keeping its remaining values as written.
func (self *SidecarRedactions) Drop(askId string) (string, error) {
	return self.call(sidecar.RedactionsDaemonMethodDrop, nil, nil, askId)
}

// Performs a single read or confirmed change. No value enters the reply.
func (self *SidecarRedactions) call(method string, value []byte, decisions []*sidecar.RedactionDecision, ask string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		if !self.available() {
			return "", sidecar.ErrSidecarClosed
		}
		if (method == sidecar.RedactionsDaemonMethodPreview || method == sidecar.RedactionsDaemonMethodRedact) && len(value) == 0 {
			return "", sidecar.ErrRedactionAnswer
		}
		var result any
		var err error
		switch {
		case self.args.local != nil:
			if !self.args.local.RedactionsPersonal() {
				return "", sidecar.ErrRedactionsTagged
			}
			list, err := self.args.local.Redactions()
			if err != nil {
				return "", err
			}
			switch method {
			case sidecar.RedactionsDaemonMethodList:
				result, err = self.args.local.RedactionsView()
			case sidecar.RedactionsDaemonMethodPreview:
				result, err = self.args.local.PreviewRedaction(self.ctx, value)
			case sidecar.RedactionsDaemonMethodRedact:
				result, err = self.args.local.RedactValue(self.ctx, value)
			case sidecar.RedactionsDaemonMethodDisplay:
				result, err = self.args.local.RedactedDisplay(value)
			case sidecar.RedactionsDaemonMethodDecide:
				result, err = self.args.local.DecideRedactions(self.ctx, decisions)
			case sidecar.RedactionsDaemonMethodDrop:
				result, err = list.Drop(ask)
			default:
				return "", sidecar.ErrRedactionAnswer
			}
			if err != nil {
				return "", err
			}
		case self.args.remote != nil:
			remote := self.args.remote
			scope := sidecarAutoApprovalsRemoteScopeOf(remote)
			if !self.available() || scope.closed {
				return "", sidecar.ErrSidecarClosed
			}
			if scope.network == "" {
				return "", errors.New("redactions require a paired network")
			}
			var params any
			switch method {
			case sidecar.RedactionsDaemonMethodList:
				params = &sidecar.RedactionsListParams{Network: scope.network}
			case sidecar.RedactionsDaemonMethodPreview, sidecar.RedactionsDaemonMethodRedact, sidecar.RedactionsDaemonMethodDisplay:
				secret := bytes.Clone(value)
				defer clear(secret)
				params = &sidecar.RedactionsValueParams{Network: scope.network, Value: secret}
			case sidecar.RedactionsDaemonMethodDecide:
				params = &sidecar.RedactionsDecideParams{Network: scope.network, Decisions: decisions}
			case sidecar.RedactionsDaemonMethodDrop:
				params = &sidecar.RedactionsDropParams{Network: scope.network, Ask: ask}
			default:
				return "", sidecar.ErrRedactionAnswer
			}
			confirmed := method != sidecar.RedactionsDaemonMethodList && method != sidecar.RedactionsDaemonMethodPreview &&
				method != sidecar.RedactionsDaemonMethodDisplay
			switch method {
			case sidecar.RedactionsDaemonMethodList:
				result = &sidecar.RedactionListView{}
			case sidecar.RedactionsDaemonMethodPreview:
				result = &sidecar.RedactionPreview{}
			case sidecar.RedactionsDaemonMethodDisplay:
				result = &sidecar.RedactionDisplay{}
			default:
				result = &sidecar.RedactionDecided{}
			}
			if err := remote.call(self.ctx, method, params, confirmed, result); err != nil {
				return "", err
			}
			if scope != sidecarAutoApprovalsRemoteScopeOf(remote) {
				return "", sidecar.ErrSidecarClosed
			}
		default:
			return "", ErrSidecarComputeNotBuilt
		}
		if !self.available() {
			return "", sidecar.ErrSidecarClosed
		}
		// Only the displayed metadata and decision ids belong in the app.
		// A newer daemon may add fields. Never relay untyped reply bytes.
		if list, ok := result.(*sidecar.RedactionListView); ok {
			for _, entry := range list.Entries {
				if entry != nil {
					entry.Fingerprint = ""
					entry.Length = 0
				}
			}
		}
		data, err := json.Marshal(result)
		return string(data), err
	})
}
