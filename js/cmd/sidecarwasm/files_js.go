//go:build js && wasm && sidecar_page

// ur.io's files in the page Worker (DESIGN-COMPUTE §39.11, §39.13 to §39.20; CO-48, CO-78, CO-80): the part that puts
// the root's files page host (sidecar's file_page_host.go) over the network's Sidecar, so the bot tab on ur.io's pages
// finds a file, shows its card, edits it in ur's built-in editor, and shares or downloads a copy.
//
//   - fileCall(requestJson, text): one file_* request, its text beside it as a string where the operation takes one and
//     undefined otherwise. It answers {reply, text, content}: the reply's JSON; the editor's text, or null; and an
//     export's bytes as a Uint8Array, or null. A text past the editor's bound is refused too_large before it is copied
//     into this Worker's memory, which never shrinks.
//   - The page host is closed with the network, which leaves every editor it opened. Its requests wait on
//     programsAuthorized, the rule the programs' status has: this network must be a page opened as one of the member's
//     devices, admitted, its identity standing in its config replica, and reading the member's own vault under its
//     consent. On a read-only page, a quick burner or after a sign-out every request is refused.
//
// A file_* request sent through handle reaches no part: contents never travel in a request's JSON.

package main

import (
	"context"
	"encoding/json"
	"syscall/js"

	"github.com/urnetwork/sidecar"

	"github.com/urnetwork/sdk/js/sidecarworker"
)

// The part's name in the network's status.
const pageFilesComponentName = "files"

// The global's call for a file_* request.
const pageFilesCallName = "fileCall"

func init() {
	registerPageComponent(&pageComponentRegistration{name: pageFilesComponentName, start: startPageFiles})
	registerPageCall(pageFilesCallName, func(worker *pageWorker, args []js.Value) js.Value {
		requestJson, ok := stringArgument(args)
		text := js.Undefined()
		if 1 < len(args) {
			text = args[1]
		}
		return newBrowserPromise(func() (js.Value, error) {
			if !ok {
				return js.Undefined(), errPageCall("fileCall takes its request as a JSON string")
			}
			return worker.fileCall(worker.ctx, []byte(requestJson), text), nil
		})
	})
}

// The network's files page host.
type pageFiles struct {
	host *sidecar.FilePageHost
}

// The page host over the network's Sidecar, behind the network's authorization.
func startPageFiles(network *pageNetwork) (pageComponent, error) {
	args := network.local.FilePageHostArgs()
	args.Authorized = network.programsAuthorized
	return newPageFiles(args)
}

// The page host over args.
func newPageFiles(args *sidecar.FilePageHostArgs) (*pageFiles, error) {
	host, err := sidecar.NewFilePageHost(args)
	if err != nil {
		return nil, err
	}
	return &pageFiles{host: host}, nil
}

// Closes the page host.
func (self *pageFiles) Close() {
	self.host.Close()
}

// The opened network's files part, nil where none started or a quick burner is open.
func (self *pageWorker) files() *pageFiles {
	network := self.current()
	if network == nil || network.burner != nil {
		return nil
	}
	for _, entry := range network.components {
		if entry.name == pageFilesComponentName {
			files, _ := entry.component.(*pageFiles)
			return files
		}
	}
	return nil
}

// fileCall's answer: null for contents the reply has none of.
func pageFilesAnswer(answer *sidecar.FilePageAnswer) js.Value {
	text, content := js.Null(), js.Null()
	if answer.Text != nil {
		text = textToJs(*answer.Text)
	}
	if answer.Content != nil {
		content = bytesToJs(answer.Content)
	}
	return js.ValueOf(map[string]any{"reply": string(answer.Reply), "text": text, "content": content})
}

// A Go string as the same JS string. The browser's decoder, which reads it, drops one leading byte order mark, so a
// text that begins with one is given another to lose.
func textToJs(text string) js.Value {
	const mark = "\ufeff"
	if len(mark) <= len(text) && text[:len(mark)] == mark {
		text = mark + text
	}
	return js.ValueOf(text)
}

// A refusal of requestJson with the page Worker's code, its id repeated where it reads.
func pageFilesRefusal(requestJson []byte, code string) []byte {
	encoded, err := json.Marshal(&sidecarworker.Reply{Id: requestIdOf(string(requestJson)), Code: code})
	if err != nil {
		return []byte(`{"ok":false,"code":"failed"}`)
	}
	return encoded
}

// fileCall: the page host's answer to one request.
func (self *pageWorker) fileCall(ctx context.Context, requestJson []byte, text js.Value) js.Value {
	files := self.files()
	if files == nil {
		return pageFilesAnswer(&sidecar.FilePageAnswer{Reply: pageFilesRefusal(requestJson, sidecarworker.CodeUnavailable)})
	}
	switch text.Type() {
	case js.TypeUndefined:
		return pageFilesAnswer(files.host.Handle(ctx, requestJson, nil))
	case js.TypeString:
		// a UTF-16 unit is at least one byte of UTF-8. syscall/js reads no property of a primitive, only of its object
		if files.host.TextByteCount() < js.Global().Get("Object").Invoke(text).Get("length").Int() {
			return pageFilesAnswer(&sidecar.FilePageAnswer{Reply: pageFilesRefusal(requestJson, sidecarworker.CodeTooLarge)})
		}
		value := text.String()
		return pageFilesAnswer(files.host.Handle(ctx, requestJson, &value))
	}
	return pageFilesAnswer(&sidecar.FilePageAnswer{Reply: pageFilesRefusal(requestJson, sidecarworker.CodeInvalid)})
}
