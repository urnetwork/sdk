//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"errors"

	"github.com/urnetwork/sidecar"
)

// What is mistyped in a recovery code: said at once, by the word's place alone, and no try.
type sidecarTypingError struct {
	// SidecarCodeRecoveryWords or SidecarCodeRecoveryChecksum
	code string
	// the place, from 1, of the first word that isn't on the list; 0 for none
	wordPosition int
}

// What is mistyped in words, nil for a code that can be tried.
func sidecarTypingErrorOf(words *sidecarTeamSecret) *sidecarTypingError {
	var code *sidecar.RecoveryCode
	err := sidecar.ErrRecoveryCodeWords
	words.use(func(value []byte) { code, err = sidecar.ParseRecoveryCodeBytes(value) })
	if err == nil {
		code.Erase()
		return nil
	}
	typed := &sidecarTypingError{code: SidecarCodeRecoveryWords}
	if errors.Is(err, sidecar.ErrRecoveryCodeChecksum) {
		typed.code = SidecarCodeRecoveryChecksum
	}
	var wordError *sidecar.RecoveryCodeWordError
	if errors.As(err, &wordError) {
		typed.wordPosition = wordError.Position
	}
	return typed
}
