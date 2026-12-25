package main

// The table of points that a page does without. Decred's secp256k1 has 698,032 bytes of them as text, to multiply its base
// point faster. Its build tag for small devices multiplies without them, but its text stays: an init names it, so Go's linker
// keeps it. So a page's program is built with that tag, and the text, which nothing can read then, is left out of it.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
)

// The tag that secp256k1 takes for a small device. No other package of a page's programs has a file for it, or one without
// it (TestPointTableTagChangesNoOtherPackage).
const pointTableTag = "tinygo"

// secp256k1's text of points (compressedbytepoints.go), and the only function that reads it (curve.go).
const (
	pointTableStart     = "eJyk2wNCIAgAAMBs27Zt27a52bZt27Zt"
	pointTableByteCount = 698032
	pointTableSha256    = "849ecbc4b7aeeb4e0697a5b4a526d18a806bbfe95f536950ef2f528443d31d90"
	pointTableReader    = "github.com/decred/dcrd/dcrec/secp256k1/v4.scalarBaseMultNonConstFast"
)

// go build's args with a tag more.
func withBuildTag(args []string, tag string) []string {
	args = slices.Clone(args)
	for i, arg := range args {
		if strings.HasPrefix(arg, "-tags=") {
			args[i] += "," + tag
			return args
		}
		if arg == "-tags" && i+1 < len(args) {
			args[i+1] += "," + tag
			return args
		}
	}
	return append([]string{"-tags=" + tag}, args...)
}

// Leaves the text out of a program that has it and not its reader. Another text, as of another version, stays: the program is
// larger then, and right. It asks for the reader by its name, so before the names are taken out.
func dropPointTable(memory []byte) {
	start := bytes.Index(memory, []byte(pointTableStart))
	if start < 0 || len(memory) < start+pointTableByteCount || bytes.Contains(memory, []byte("\x00"+pointTableReader+"\x00")) {
		return
	}
	table := memory[start : start+pointTableByteCount]
	if sum := sha256.Sum256(table); hex.EncodeToString(sum[:]) == pointTableSha256 {
		clear(table)
	}
}
