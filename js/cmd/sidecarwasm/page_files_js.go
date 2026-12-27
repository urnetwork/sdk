//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

// The files that pass between ur.io's page and the Worker's view controllers (page_controllers_js.go), which have no
// disk to read one from:
//
//	filePut(requestJson, file)  {id, op: "file_put", purpose}: copies a file the person picked, a Blob, and answers the
//	                            name a controller opens it by. For "store_import", file is the page's list
//	                            of {path, file}, an export of the network's storage, which stays the browser's
//	                            and is read from there (storage_import_js.go)
//	fileTake(requestJson)       {id, op: "file_take", file}: hands over a file that a controller wrote (its snapshot's
//	                            written_file, or saved_file.path of a mail), once, as {reply, blob}; and one of a
//	                            readable copy (waiting_file.key), until the page says that it is saved (takeout_js.go)
//
//   - A file too large is refused by its size, before a byte of it is read. How many are held, and how much together,
//     is bounded by the holder (sdk's sidecar_page_files.go).
//   - Only a full member device has them, by the same admission as the controllers. An export is given back on a device
//     that isn't one yet, and reaches the views alone that open before the admission. All of them end with the view that
//     reads or wrote them, with the enrollment, at a lock, at sign-out and with the Worker.
//   - worker.js takes these from its own frame alone, and never relays them. The page gives no path and no name, and
//     the person's name of the file never comes here: one that goes with a message has it from the act that attaches it.

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"syscall/js"

	"github.com/urnetwork/sidecar"

	"github.com/urnetwork/sdk"

	"github.com/urnetwork/sdk/js/sidecarworker"
)

const (
	pageFilePutOperation  = "file_put"
	pageFileTakeOperation = "file_take"

	// what the page may pick a file for
	pageFilePurposeProgramImport = "program_import"
	pageFilePurposeStoreImport   = "store_import"
	// to go with a mail or with a message to support
	pageFilePurposeMessageFile = "message_file"

	pageFileRequestMaxByteCount = 1024
)

func init() {
	registerPageCall("filePut", func(worker *pageWorker, args []js.Value) js.Value {
		requestJson, ok := stringArgument(args)
		file := js.Undefined()
		if 1 < len(args) {
			file = args[1]
		}
		return newBrowserPromise(func() (js.Value, error) {
			if !ok {
				return js.Undefined(), errPageCall("filePut takes its request as a JSON string")
			}
			return js.ValueOf(string(worker.controllers().putFile([]byte(requestJson), file))), nil
		})
	})
	registerPageCall("fileTake", func(worker *pageWorker, args []js.Value) js.Value {
		requestJson, ok := stringArgument(args)
		return newBrowserPromise(func() (js.Value, error) {
			if !ok {
				return js.Undefined(), errPageCall("fileTake takes its request as a JSON string")
			}
			reply, blob := worker.controllers().takeFile([]byte(requestJson))
			return js.ValueOf(map[string]any{"reply": string(reply), "blob": blob}), nil
		})
	})
}

// The opened network's view controllers, nil where none started or a quick burner is open.
func (self *pageWorker) controllers() *pageControllers {
	network := self.current()
	if network == nil || network.burner != nil {
		return nil
	}
	for _, entry := range network.components {
		if controllers, ok := entry.component.(*pageControllers); ok {
			return controllers
		}
	}
	return nil
}

type pageFileRequest struct {
	Id        string `json:"id"`
	Operation string `json:"op"`
	Purpose   string `json:"purpose"`
	File      string `json:"file"`
}

type pageFileReply struct {
	Id   string `json:"id"`
	Ok   bool   `json:"ok"`
	Code string `json:"code,omitempty"`
	File string `json:"file,omitempty"`
}

// The request, or the refusal that answers it.
func pageFileRequestOf(raw []byte, operation string) (*pageFileRequest, *pageFileReply) {
	request := &pageFileRequest{}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if pageFileRequestMaxByteCount < len(raw) || decoder.Decode(request) != nil || decoder.Decode(new(any)) != io.EOF || !pageRequestIdReadable(request.Id) {
		return nil, &pageFileReply{Code: sidecarworker.CodeInvalid}
	}
	reply := &pageFileReply{Id: request.Id}
	if request.Operation != operation {
		reply.Code = sidecarworker.CodeInvalid
		return nil, reply
	}
	return request, reply
}

// Answers with file's name, or with why it is refused. Why it could not be read is not the page's (I-13).
func (self *pageFileReply) answer(file string, err error) []byte {
	switch {
	case err == nil:
		self.Ok, self.File = true, file
	case errors.Is(err, errPageControllerArgs):
		self.Code = sidecarworker.CodeInvalid
	case errors.Is(err, errPageView):
		self.Code = sidecarworker.CodeUnavailable
	case errors.Is(err, sdk.ErrPageFileTooLarge):
		self.Code = sidecarworker.CodeTooLarge
	case errors.Is(err, sdk.ErrPageFile):
		self.Code = sidecarworker.CodeNotFound
	default:
		self.Code = sidecarworker.CodeRefused
	}
	encoded, _ := json.Marshal(self)
	return encoded
}

func (self *pageControllers) putFile(raw []byte, file js.Value) []byte {
	request, reply := pageFileRequestOf(raw, pageFilePutOperation)
	if request == nil {
		return reply.answer("", errPageControllerArgs)
	}
	if request.Purpose == pageFilePurposeStoreImport {
		return reply.answer(self.putStoreImport(request, file))
	}
	return reply.answer(func() (string, error) {
		if request.Purpose != pageFilePurposeProgramImport && request.Purpose != pageFilePurposeMessageFile || request.File != "" ||
			file.Type() != js.TypeObject || !file.InstanceOf(js.Global().Get("Blob")) {
			return "", errPageControllerArgs
		}
		if self == nil {
			return "", errPageView
		}
		identity, ok := self.standing(self.admitted)
		if !ok {
			return "", errPageView
		}
		owner, ok := self.ownerOf(self.admitted, identity)
		if !ok {
			return "", errPageView
		}
		// its stream is not opened before the first byte is asked for
		input := &pageFileInput{file: file}
		defer input.Close()
		return owner.AddPageFile(int64(file.Get("size").Float()), input)
	}())
}

// Holds the export in the page's list for "Restore from an export", which opens before the admission.
func (self *pageControllers) putStoreImport(request *pageFileRequest, files js.Value) (string, error) {
	if request.File != "" {
		return "", errPageControllerArgs
	}
	folder, err := newPageStorageImportFolder(files)
	if errors.Is(err, errPageStorageImportFiles) {
		return "", errPageControllerArgs
	}
	if err != nil {
		return "", err
	}
	if self == nil {
		return "", errPageView
	}
	identity, ok := self.standing(self.enrolled)
	if !ok {
		return "", errPageView
	}
	owner, ok := self.ownerOf(self.enrolled, identity)
	if !ok {
		return "", errPageView
	}
	return owner.AddPageFolder(folder)
}

func (self *pageControllers) takeFile(raw []byte) ([]byte, js.Value) {
	request, reply := pageFileRequestOf(raw, pageFileTakeOperation)
	if request == nil {
		return reply.answer("", errPageControllerArgs), js.Null()
	}
	if takeout := self.pageTakeout(); takeout != nil && request.Purpose == "" && request.File != "" {
		// one of a readable copy, which can be large: the browser reads it itself
		if _, ok := self.standing(self.admitted); !ok {
			return reply.answer("", errPageView), js.Null()
		}
		if file, waits, err := takeout.take(request.File); waits {
			if err != nil {
				return reply.answer("", err), js.Null()
			}
			return reply.answer(request.File, nil), file
		}
	}
	data, err := func() ([]byte, error) {
		if request.Purpose != "" || request.File == "" {
			return nil, errPageControllerArgs
		}
		if self == nil {
			return nil, errPageView
		}
		if _, ok := self.standing(self.admitted); !ok {
			return nil, errPageView
		}
		owner := func() *sdk.Sidecar {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			return self.admitted.owner
		}()
		if owner == nil {
			return nil, sdk.ErrPageFile
		}
		return owner.TakePageFile(request.File)
	}()
	if err != nil {
		return reply.answer("", err), js.Null()
	}
	parts := js.Global().Get("Array").New(bytesToJs(data))
	options := js.ValueOf(map[string]any{"type": sidecar.AgentxMediaType})
	return reply.answer(request.File, nil), js.Global().Get("Blob").New(parts, options)
}

// A Blob's bytes, whose stream opens at the first read.
type pageFileInput struct {
	file   js.Value
	reader *pageBlobReader
}

func (self *pageFileInput) Read(data []byte) (int, error) {
	if self.reader == nil {
		self.reader = newPageBlobReader(self.file)
	}
	return self.reader.Read(data)
}

func (self *pageFileInput) Close() {
	if self.reader != nil {
		self.reader.Close()
	}
}
