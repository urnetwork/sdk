//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

// ur.io's page sends its member's mail to addresses outside URnetwork itself, while it is open (sidecar's DESIGN 14.9,
// D-SMTP-18; owner decision 1214). This Worker holds the connection to the mail server and plans the send. The proof,
// which takes seconds of a processor, is made by a second program in a Worker of its own (owner decision 1340; sidecar's
// smtpproof/cmd/smtpproofworker), so this one answers the page meanwhile. The second program is loaded for the first mail
// outside, or later for a new measure of this browser, and ends a while after its last proof.
//
// What crosses the channel is the mail's text and the keys of its connection. Both ends are the key origin's own.

package main

import (
	"context"
	"encoding/binary"
	"errors"
	"time"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/smtpproof"
)

const (
	// The global function worker.js sets (page_port_js.go), and what it is asked for.
	pageProgramFunctionName = "urnetworkSidecarProgramWorker"
	pageProofProgramName    = "proof"
	// An answer's first octet, before the proof: another octet stands alone and means that there is none.
	pageProofMade = 1
	// How long the program stays after a proof. A mail's proofs follow each other, with the mail server's answers in
	// between; its memory, up to about 130 MiB, goes only with it.
	pageProofIdleTimeout = time.Minute
)

var (
	errPageProofRefused = errors.New("the proof's program could not make the proof")
	errPageProofProgram = errors.New("the proof's program is gone")
)

// Registers the part, which every opened network on this leg then takes.
func init() {
	registerPageComponent(&pageComponentRegistration{name: "smtp-prover", configure: configurePageSmtpProver})
}

// Gives the network's Sidecar its prover, which measures this browser only once a mail waits for it.
func configurePageSmtpProver(settings *sidecar.SidecarSettings) error {
	program := newPageProofProgram(pageProofIdleTimeout)
	settings.Connect.SmtpProver = smtpproof.NewProverWith(smtpproof.DefaultProverSettings(), program.prove)
	settings.Connect.SmtpSender.ProverMeasureOnSend = true
	return nil
}

// The second program, opened when a proof needs it. It makes one proof at a time.
type pageProofProgram struct {
	idleTimeout time.Duration
	// held by whoever uses what follows
	turn chan struct{}
	// nil while the program doesn't run
	port *pagePort
	// proofs asked for so far
	proofCount int
}

func newPageProofProgram(idleTimeout time.Duration) *pageProofProgram {
	return &pageProofProgram{idleTimeout: idleTimeout, turn: make(chan struct{}, 1)}
}

// See smtpproof.PartProve. A proof whose ctx ends is stopped with the program, which can't be told while it works.
func (self *pageProofProgram) prove(ctx context.Context, statement []byte, witness []byte) ([]byte, error) {
	defer clear(witness)
	select {
	case self.turn <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-self.turn }()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// a request is the statement's length in 4 octets, the statement and the witness
	request := make([]byte, 0, 4+len(statement)+len(witness))
	request = binary.BigEndian.AppendUint32(request, uint32(len(statement)))
	request = append(append(request, statement...), witness...)
	defer clear(request)
	if self.port == nil {
		self.port = openPagePort(pageProgramFunctionName, pageProofProgramName)
	}
	port := self.port
	port.send(request)
	stop := context.AfterFunc(ctx, port.close)
	answer, reason := port.next()
	if !stop() {
		self.end()
		return nil, ctx.Err()
	}
	if answer == nil {
		self.port = nil
		return nil, errors.Join(errPageProofProgram, errors.New(reason))
	}
	self.proofCount += 1
	self.endWhenIdle(self.proofCount)
	if len(answer) < 2 || answer[0] != pageProofMade {
		return nil, errPageProofRefused
	}
	return answer[1:], nil
}

// Ends the program at idleTimeout, unless it made another proof than proofCount's since.
func (self *pageProofProgram) endWhenIdle(proofCount int) {
	time.AfterFunc(self.idleTimeout, func() {
		self.turn <- struct{}{}
		defer func() { <-self.turn }()
		if self.proofCount == proofCount {
			self.end()
		}
	})
}

// Called with the turn held.
func (self *pageProofProgram) end() {
	if self.port == nil {
		return
	}
	self.port.close()
	for message, _ := self.port.next(); message != nil; message, _ = self.port.next() {
	}
	self.port = nil
}
