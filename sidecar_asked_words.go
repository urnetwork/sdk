//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_asked_words.go -- an agent's words where a person reads them before a decision: a question and its answers, a
// request, what the agent understood, its steps. By the core's one rule for untrusted text, so that nothing a screen
// would not show goes unseen. Each text takes it once: written out twice it would show the writing.

import (
	"strings"

	"github.com/urnetwork/sidecar"
)

// Sentences, their line breaks kept. What Persian, Hindi or an emoji needs stays (sidecar.ApprovalUntrustedProse).
func sidecarAskedText(text string) string {
	return sidecar.ApprovalUntrustedProse(strings.TrimSpace(text))
}

// A sentence or a name on one line.
func sidecarAskedLine(text string) string {
	return sidecarAskedText(strings.ReplaceAll(text, "\n", " "))
}

// What one agent sent another: a tab stays a tab too.
func sidecarMessageText(text string) string {
	parts := strings.Split(text, "\t")
	for i, part := range parts {
		parts[i] = sidecar.ApprovalUntrustedProse(part)
	}
	return strings.Join(parts, "\t")
}

// What is agreed to as it stands, such as a call or a command: every hidden character written out
// (sidecar.ApprovalUntrustedText), its line breaks kept.
func sidecarExactText(text string) string {
	return strings.Join(sidecar.ApprovalUntrustedLines(text), "\n")
}
