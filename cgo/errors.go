package main

/*
#include <stdlib.h>
*/
import "C"

import (
	"errors"
	"sync"

	"github.com/urnetwork/glog/v2026"
	"github.com/urnetwork/sdk/v2026"
)

// The errors the c abi handed out, by their text. An error crosses the abi as
// its text: a callback's error parameter, or an out_error. An sdk function
// that takes an error (sdk.ApiErrorKindFor, which reads Go's typed errors
// with errors.Is and errors.As) takes that text back, and goError resolves it
// to the Go error the abi handed out under it, so the sdk reads the error's
// type, never its text. A host may keep the text as it likes (the c++ wrapper
// copies it into a std::string): only its bytes are matched.
//
// Only an error the sdk reads something from by its type is kept: one whose
// kind (sdk.ApiErrorKindFor) is not "failed", or that carries the server's
// wait (sdk.ApiErrorRetryAfterMillisFor). Every other error resolves the same
// whether it is kept or not, as an error with its text and no type, which the
// sdk reads as "failed" with no wait. So the ordinary failures an app meets
// all the time (a poll while offline, a socket's end) take no place, and the
// errors that matter stay for as long as the 256 most recent of their own
// kind (cgoErrorSettings): an app can classify a stored error well after its
// callback, though the rule is still to classify in the callback. When two
// kept errors had one text, the later one is kept. Letting a kept error go is
// logged. The registry is per process: an error that crossed from another
// process (a daemon's text over its own pipe) was never handed out here.

// Tunables of the errors the abi keeps by their text.
type cgoErrorSettings struct {
	// How many of the most recent errors with a kind or a wait the abi keeps
	// for an error parameter to resolve. Such errors are rare (an unknown
	// outcome, a refusal before sending, a busy server), so 256 keeps every
	// one an app may still ask about, at a few hundred bytes each.
	// Non-positive keeps none: every text resolves to an error of no kind.
	RetainedErrorCount int
}

// A new instance on every call.
func defaultCgoErrorSettings() *cgoErrorSettings {
	return &cgoErrorSettings{
		RetainedErrorCount: 256,
	}
}

// The errors handed out, by text, oldest first. Safe for concurrent use.
type cgoErrorRegistry struct {
	settings *cgoErrorSettings

	stateLock  sync.Mutex
	textErrors map[string]error
	// the texts of textErrors, oldest first, each once
	texts []string
}

func newCgoErrorRegistry(settings *cgoErrorSettings) *cgoErrorRegistry {
	return &cgoErrorRegistry{
		settings:   settings,
		textErrors: map[string]error{},
	}
}

// The abi's one registry: the abi itself is one per process, as the handle
// registry is (handles.go).
var errorRegistry = newCgoErrorRegistry(defaultCgoErrorSettings())

// Keeps err as the error handed out under text, the most recent one.
func (self *cgoErrorRegistry) add(text string, err error) {
	if self.settings.RetainedErrorCount <= 0 {
		return
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if _, ok := self.textErrors[text]; ok {
		for i, kept := range self.texts {
			if kept == text {
				self.texts = append(self.texts[:i], self.texts[i+1:]...)
				break
			}
		}
	}
	self.textErrors[text] = err
	self.texts = append(self.texts, text)
	for self.settings.RetainedErrorCount < len(self.texts) {
		delete(self.textErrors, self.texts[0])
		self.texts = self.texts[1:]
		glog.Infof("[cgo]an error's kind was let go after %d newer errors with a kind; classify an error in its callback\n", self.settings.RetainedErrorCount)
	}
}

// The error handed out under text, if the registry still keeps it.
func (self *cgoErrorRegistry) get(text string) (error, bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	err, ok := self.textErrors[text]
	return err, ok
}

// err's text as a malloc'd c string, as cString makes one, kept with err when
// the sdk reads a kind or a wait from it, so an error parameter resolves the
// text back to it (goError). NULL for nil.
func cError(err error) *C.char {
	if err == nil {
		return nil
	}
	text := err.Error()
	if cErrorKept(err) {
		errorRegistry.add(text, err)
	}
	return cString(text)
}

// Whether the sdk reads anything from err's type: a kind other than "failed",
// or the server's wait. Any other error resolves the same from its text alone.
func cErrorKept(err error) bool {
	return sdk.ApiErrorKindFor(err) != sdk.ApiErrorKindFailed || 0 < sdk.ApiErrorRetryAfterMillisFor(err)
}

// The error an error parameter names: the Go error the abi handed out under
// its text, or an error with the text and no type. Nil for NULL.
func goError(p *C.char) error {
	if p == nil {
		return nil
	}
	text := goString(p)
	if err, ok := errorRegistry.get(text); ok {
		return err
	}
	return errors.New(text)
}
