package main

/*
#include <stdlib.h>
*/
import "C"

import (
	"errors"
	"fmt"
	"sync"

	"github.com/urnetwork/connect/v2026"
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
// kind (sdk.ApiErrorKindFor) is not "failed", that carries the server's wait
// (sdk.ApiErrorRetryAfterMillisFor), or that a failed sign-in or verify reads
// as too many tries or busy (sdk.SignInFailureKindForError,
// sdk.VerifyRefusalKindForError). Every other error
// resolves the same whether it is kept or not, as an error with its text and
// no type, which the sdk reads as "failed" with no wait. So the ordinary
// failures an app meets all the time (a poll while offline, a socket's end)
// take no place, and the errors that matter stay for as long as the 256 most
// recent of their own kind (cgoErrorSettings): an app can classify a stored
// error well after its callback, though the rule is still to classify in the
// callback. When two kept errors had one text, the later one is kept. Letting
// a kept error go is logged.
//
// A call that got no answer is ordinary, and still read by its type: a failed
// sign-in or verify says "could not connect" for it
// (sdk.SignInFailureKindUnreachable).
// The abi keeps the most recent few of those apart (noAnswerErrorRegistry), so
// a stream of them (an app's polls while offline) never lets an error above
// go, and letting one of them go is not logged. An app classifies one in its
// callback.
//
// The registries are per process: an error that crossed from another process
// (a daemon's text over its own pipe) was never handed out here.
//
// An answer that reached the host and does not decode there is an error only
// the host sees. The host has the abi hand it out
// (urnet_unreadable_answer_error), so the sdk reads that one by its type too:
// the call may have taken effect, and is re-checked, never simply made again.

// Tunables of the errors the abi keeps by their text.
type cgoErrorSettings struct {
	// How many of the most recent errors with a kind or a wait the abi keeps
	// for an error parameter to resolve. Such errors are rare (an unknown
	// outcome, a refusal before sending, a busy server, too many tries), and
	// an answer that never decodes has one text however often it comes, so
	// 256 keeps every one an app may still ask about, at a few hundred bytes
	// each. Non-positive keeps none: every text resolves to an error of no
	// kind.
	RetainedErrorCount int
	// How many of the most recent errors of a call that got no answer the abi
	// keeps, apart from the errors above, for an error parameter to resolve.
	// Every call fails so while the device is offline, so the count is small:
	// enough for the calls in flight when the connection went, each
	// classified in its callback. Non-positive keeps none.
	RetainedNoAnswerErrorCount int
}

// A new instance on every call.
func defaultCgoErrorSettings() *cgoErrorSettings {
	return &cgoErrorSettings{
		RetainedErrorCount:         256,
		RetainedNoAnswerErrorCount: 32,
	}
}

// The errors handed out, by text, oldest first. Safe for concurrent use.
type cgoErrorRegistry struct {
	// how many texts it keeps; non-positive keeps none
	retainedCount int
	// whether letting an error go is logged: the errors it keeps are rare
	letGoLogged bool

	stateLock  sync.Mutex
	textErrors map[string]error
	// the texts of textErrors, oldest first, each once
	texts []string
}

// The registry of the errors with a kind or a wait.
func newCgoErrorRegistry(settings *cgoErrorSettings) *cgoErrorRegistry {
	return &cgoErrorRegistry{
		retainedCount: settings.RetainedErrorCount,
		letGoLogged:   true,
		textErrors:    map[string]error{},
	}
}

// The registry of the errors of a call that got no answer.
func newCgoNoAnswerErrorRegistry(settings *cgoErrorSettings) *cgoErrorRegistry {
	return &cgoErrorRegistry{
		retainedCount: settings.RetainedNoAnswerErrorCount,
		textErrors:    map[string]error{},
	}
}

// The abi's registries: the abi itself is one per process, as the handle
// registry is (handles.go).
var errorRegistry = newCgoErrorRegistry(defaultCgoErrorSettings())
var noAnswerErrorRegistry = newCgoNoAnswerErrorRegistry(defaultCgoErrorSettings())

// Keeps err as the error handed out under text, the most recent one.
func (self *cgoErrorRegistry) add(text string, err error) {
	if self.retainedCount <= 0 {
		return
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeWithLock(text)
	self.textErrors[text] = err
	self.texts = append(self.texts, text)
	for self.retainedCount < len(self.texts) {
		delete(self.textErrors, self.texts[0])
		self.texts = self.texts[1:]
		if self.letGoLogged {
			glog.Infof("[cgo]an error's kind was let go after %d newer errors with a kind; classify an error in its callback\n", self.retainedCount)
		}
	}
}

// Lets the error handed out under text go, if the registry keeps one: a later
// error with the text was kept in the other registry.
func (self *cgoErrorRegistry) remove(text string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeWithLock(text)
}

func (self *cgoErrorRegistry) removeWithLock(text string) {
	if _, ok := self.textErrors[text]; !ok {
		return
	}
	delete(self.textErrors, text)
	for i, kept := range self.texts {
		if kept == text {
			self.texts = append(self.texts[:i], self.texts[i+1:]...)
			break
		}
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
// the sdk reads a kind or a wait from it, or when it is a call that got no
// answer, so an error parameter resolves the text back to it (goError). NULL
// for nil.
func cError(err error) *C.char {
	if err == nil {
		return nil
	}
	text := err.Error()
	switch {
	case cErrorKept(err):
		noAnswerErrorRegistry.remove(text)
		errorRegistry.add(text, err)
	case cErrorNoAnswer(err):
		errorRegistry.remove(text)
		noAnswerErrorRegistry.add(text, err)
	}
	return cString(text)
}

// Whether the sdk reads a kind other than "failed", or the server's wait, from
// err's type, other than that the call got no answer. Any other error resolves
// the same from its text alone.
func cErrorKept(err error) bool {
	if sdk.ApiErrorKindFor(err) != sdk.ApiErrorKindFailed || 0 < sdk.ApiErrorRetryAfterMillisFor(err) {
		return true
	}
	switch sdk.SignInFailureKindForError(err) {
	case sdk.SignInFailureKindTooManyTries, sdk.SignInFailureKindBusy:
		return true
	default:
		return false
	}
}

// Whether err is a call that got no answer, which a failed sign-in or verify
// reads by its type (sdk.SignInFailureKindUnreachable).
func cErrorNoAnswer(err error) bool {
	return sdk.SignInFailureKindForError(err) == sdk.SignInFailureKindUnreachable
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
	if err, ok := noAnswerErrorRegistry.get(text); ok {
		return err
	}
	return errors.New(text)
}

// urnet_unreadable_answer_error hands out the error of an answer that reached
// the host and does not decode there, with the decoder's words: the error Go
// gives an answer it can't decode itself (connect.HttpAnswerUnreadableError),
// whose kind is sdk.ApiErrorKindOutcomeUnknown.
//
//export urnet_unreadable_answer_error
func urnet_unreadable_answer_error(detail *C.char) *C.char {
	defer cgoGuard("urnet_unreadable_answer_error")
	return cError(fmt.Errorf("the answer could not be read: %w", &connect.HttpAnswerUnreadableError{Err: errors.New(goString(detail))}))
}
