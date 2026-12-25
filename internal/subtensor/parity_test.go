package subtensor

// Full parity of this package's own SCALE, metadata, era, extrinsic, signing
// payload and storage key code with other implementations of them:
//
//   - the corpus testdata/gen_parity_corpus.go makes with GSRPC
//     (github.com/centrifuge/go-substrate-rpc-client/v4), over random and edge
//     inputs. The sdk does not link GSRPC, so its answers are committed.
//   - the vectors GSRPC's own codec tests publish.
//   - a second encoder in this file, over inputs that are new on every run. The
//     seed is logged.

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/ChainSafe/go-schnorrkel"
)

type parityCorpus struct {
	MetadataSha256  string            `json:"metadata_sha256"`
	MetadataDigests map[string]string `json:"metadata_digests"`
	MetadataLines   map[string]int    `json:"metadata_lines"`
	Compacts        []struct {
		Value string `json:"value"`
		Bytes string `json:"bytes"`
	} `json:"compacts"`
	CompactReads []struct {
		Bytes string `json:"bytes"`
		// empty when GSRPC refuses the bytes
		Value string `json:"value"`
		Taken int    `json:"taken"`
	} `json:"compact_reads"`
	Values []struct {
		Type  uint32 `json:"type"`
		Bytes string `json:"bytes"`
		Text  string `json:"text"`
		// the text with each signed integer read as the unsigned one with the
		// same bits, when that is another text
		UnsignedText string `json:"unsigned_text"`
	} `json:"values"`
	Primitives []struct {
		Primitive    uint8  `json:"primitive"`
		Bytes        string `json:"bytes"`
		Text         string `json:"text"`
		UnsignedText string `json:"unsigned_text"`
	} `json:"primitives"`
	Extrinsics   []parityExtrinsic `json:"extrinsics"`
	LongPayloads []struct {
		Payload   string `json:"payload"`
		Signer    string `json:"signer"`
		Signature string `json:"signature"`
	} `json:"long_payloads"`
	StorageKeys []struct {
		Pallet string   `json:"pallet"`
		Item   string   `json:"item"`
		Args   []string `json:"args"`
		Key    string   `json:"key"`
	} `json:"storage_keys"`
	StakeInfos []struct {
		Hotkey  string `json:"hotkey"`
		Coldkey string `json:"coldkey"`
		Netuid  uint16 `json:"netuid"`
		Present bool   `json:"present"`
		Stake   uint64 `json:"stake"`
		Bytes   string `json:"bytes"`
	} `json:"stake_infos"`
	FeeQuotes []struct {
		Fee   uint64 `json:"fee"`
		Bytes string `json:"bytes"`
	} `json:"fee_quotes"`
}

type parityExtrinsic struct {
	Call               string `json:"call"`
	Hotkey             string `json:"hotkey"`
	Netuid             uint16 `json:"netuid"`
	AmountRao          uint64 `json:"amount_rao"`
	LimitRao           uint64 `json:"limit_rao"`
	CommitmentHash     string `json:"commitment_hash"`
	Genesis            string `json:"genesis"`
	SpecVersion        uint32 `json:"spec_version"`
	TransactionVersion uint32 `json:"transaction_version"`
	BirthBlock         uint64 `json:"birth_block"`
	BirthHash          string `json:"birth_hash"`
	Nonce              uint32 `json:"nonce"`
	Signer             string `json:"signer"`
	Signature          string `json:"signature"`
	CallBytes          string `json:"call_bytes"`
	Payload            string `json:"payload"`
	Extrinsic          string `json:"extrinsic"`
	ForFee             string `json:"for_fee"`
	Blake2b256         string `json:"blake2b_256"`
}

func testParityCorpus(t *testing.T) *parityCorpus {
	t.Helper()
	encoded, err := os.ReadFile("testdata/parity-corpus.json.gz.base64")
	if err != nil {
		t.Fatal(err)
	}
	compressed, err := base64.StdEncoding.DecodeString(string(encoded))
	if err != nil {
		t.Fatal(err)
	}
	reader, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	corpus := &parityCorpus{}
	if err := json.Unmarshal(raw, corpus); err != nil {
		t.Fatal(err)
	}
	if corpus.MetadataSha256 != runtime486MetadataSha256 {
		t.Fatalf("the corpus is of other metadata: %s", corpus.MetadataSha256)
	}
	return corpus
}

// New inputs on every run; the logged seed repeats a failed one.
func testParityRandom(t *testing.T) *rand.Rand {
	t.Helper()
	seed := rand.Uint64()
	t.Logf("parity seed %d", seed)
	return rand.New(rand.NewPCG(seed, 0))
}

// A value as the corpus writes it down. Nil is a bit sequence, which this
// package steps over.
func testParityText(t *testing.T, value any) string {
	t.Helper()
	fieldsText := func(fields *valueFields) string {
		parts := []string{}
		for i, field := range fields.values {
			parts = append(parts, fields.names[i]+"="+testParityText(t, field))
		}
		return "{" + strings.Join(parts, ",") + "}"
	}
	switch value := value.(type) {
	case nil:
		return "bits"
	case bool, uint64, *big.Int:
		return fmt.Sprint(value)
	case string:
		return "s" + hex.EncodeToString([]byte(value))
	case []byte:
		return "x" + hex.EncodeToString(value)
	case []any:
		parts := []string{}
		for _, elem := range value {
			parts = append(parts, testParityText(t, elem))
		}
		return "[" + strings.Join(parts, ",") + "]"
	case *valueFields:
		return fieldsText(value)
	case *valueVariant:
		return fmt.Sprintf("%s#%d%s", value.name, value.index, fieldsText(value.fields))
	default:
		t.Fatalf("a value of %T", value)
		return ""
	}
}

// The metadata as text, one line for each thing this package reads from it, in
// the generator's format.
func testParityListing(t *testing.T, meta *Metadata) map[string][]string {
	t.Helper()
	lines := map[string][]string{}
	add := func(section string, format string, args ...any) {
		lines[section] = append(lines[section], fmt.Sprintf(format, args...))
	}
	fieldList := func(fields []metadataField) string {
		parts := []string{}
		for _, field := range fields {
			parts = append(parts, fmt.Sprintf("%s:%d", field.name, field.ty))
		}
		return "(" + strings.Join(parts, ",") + ")"
	}
	for id, ty := range meta.types {
		params := []string{}
		for _, param := range ty.params {
			paramId := "-"
			if param.hasType {
				paramId = fmt.Sprint(param.ty)
			}
			params = append(params, param.name+":"+paramId)
		}
		def := ""
		switch ty.kind {
		case typeDefComposite:
			def = "composite" + fieldList(ty.fields)
		case typeDefVariant:
			parts := []string{}
			for _, variant := range ty.variants {
				parts = append(parts, fmt.Sprintf("%s@%d%s", variant.name, variant.index, fieldList(variant.fields)))
			}
			def = "variant(" + strings.Join(parts, ";") + ")"
		case typeDefSequence:
			def = fmt.Sprintf("sequence(%d)", ty.elem)
		case typeDefArray:
			def = fmt.Sprintf("array(%d,%d)", ty.length, ty.elem)
		case typeDefTuple:
			parts := []string{}
			for _, elem := range ty.tuple {
				parts = append(parts, fmt.Sprint(elem))
			}
			def = "tuple(" + strings.Join(parts, ",") + ")"
		case typeDefPrimitive:
			def = fmt.Sprintf("primitive(%d)", ty.primitive)
		case typeDefCompact:
			def = fmt.Sprintf("compact(%d)", ty.elem)
		case typeDefBitSequence:
			def = fmt.Sprintf("bits(%d)", ty.store)
		}
		add("types", "%d %s <%s> %s", id, strings.Join(ty.path, "::"), strings.Join(params, ","), def)
	}
	optionalId := func(has bool, id uint32) string {
		if !has {
			return "-"
		}
		return fmt.Sprint(id)
	}
	valueText := func(raw []byte, id uint32) string {
		value, err := meta.decodeValue(raw, id)
		if err != nil {
			t.Fatalf("type %d of %x: %v", id, raw, err)
		}
		return testParityText(t, value)
	}
	for index, pallet := range meta.palletsByIndex {
		add("pallets", "%d %s calls %s events %s errors %s", index, pallet.name,
			optionalId(pallet.hasCalls, pallet.calls), optionalId(pallet.hasEvents, pallet.events), optionalId(pallet.hasErrors, pallet.errors))
		for name, constant := range pallet.constants {
			add("constants", "%s.%s %d %x", pallet.name, name, constant.ty, constant.value)
			add("constant values", "%s.%s %s", pallet.name, name, valueText(constant.value, constant.ty))
		}
		for name, entry := range pallet.storage {
			add("storage", "%s.%s optional %t hashers %x key %d value %d %x", pallet.name, name, entry.optional, entry.hashers, entry.keyType, entry.valueType, entry.fallback)
			if !entry.optional {
				add("fallback values", "%s.%s %s", pallet.name, name, valueText(entry.fallback, entry.valueType))
			}
		}
	}
	add("extrinsic", "type %d version %d", meta.extrinsicType, meta.extrinsicVersion)
	for _, extension := range meta.extensions {
		add("extrinsic", "%s %d %d", extension.identifier, extension.ty, extension.additional)
	}
	return lines
}

// Every type, pallet, constant, storage entry and signed extension this package
// reads out of a real runtime's metadata is what GSRPC reads, and so is every
// constant's and storage default's value.
func TestParityMetadata(t *testing.T) {
	corpus := testParityCorpus(t)
	listing := testParityListing(t, runtime486Metadata(t))
	if len(corpus.MetadataDigests) != 7 || len(listing) != len(corpus.MetadataDigests) {
		t.Fatalf("%d sections, the corpus has %d", len(listing), len(corpus.MetadataDigests))
	}
	for section, want := range corpus.MetadataDigests {
		lines := listing[section]
		slices.Sort(lines)
		if len(lines) != corpus.MetadataLines[section] {
			t.Errorf("%s: %d lines, GSRPC has %d", section, len(lines), corpus.MetadataLines[section])
		}
		digest := sha256.Sum256([]byte(strings.Join(lines, "\n")))
		if hex.EncodeToString(digest[:]) != want {
			t.Errorf("%s differ from GSRPC's: digest %x, want %s", section, digest, want)
		}
	}
}

// A random value of every type in the runtime, and blocks of events and
// accounts, reads as GSRPC wrote it, but for the sign of a negative integer
// (TestParityKnownDifferenceSignedIntegerReadsUnsigned). A byte more or any
// number of bytes fewer is an error.
func TestParityValues(t *testing.T) {
	corpus := testParityCorpus(t)
	meta := runtime486Metadata(t)
	if len(corpus.Values) < 500 {
		t.Fatalf("%d values", len(corpus.Values))
	}
	types := map[uint32]bool{}
	negatives := 0
	for _, row := range corpus.Values {
		types[row.Type] = true
		raw := testUnhex(t, row.Bytes)
		value, err := meta.decodeValue(raw, row.Type)
		if err != nil {
			t.Errorf("type %d of %s: %v", row.Type, row.Bytes, err)
			continue
		}
		want := row.Text
		if row.UnsignedText != "" {
			negatives += 1
			want = row.UnsignedText
		}
		if got := testParityText(t, value); got != want {
			t.Errorf("type %d of %s\n got %s\nwant %s", row.Type, row.Bytes, got, want)
		}
		if _, err := meta.decodeValue(append(slices.Clone(raw), 0), row.Type); err == nil {
			t.Errorf("type %d of %s: a trailing byte passed", row.Type, row.Bytes)
		}
		for length := range raw {
			if _, err := meta.decodeValue(raw[:length], row.Type); err == nil {
				t.Errorf("type %d of %s: the first %d bytes passed", row.Type, row.Bytes, length)
			}
		}
	}
	for _, storage := range [][2]string{{"System", "Events"}, {"System", "Account"}} {
		entry, ok := meta.storageEntry(storage[0], storage[1])
		if !ok || !types[entry.valueType] {
			t.Errorf("no value of %s.%s", storage[0], storage[1])
		}
	}
	t.Logf("%d values of %d of %d types, %d with a negative integer", len(corpus.Values), len(types), len(meta.types), negatives)
}

// Each primitive scale-info has reads as GSRPC wrote it, whether or not this
// runtime uses it, but for the sign of a negative integer
// (TestParityKnownDifferenceSignedIntegerReadsUnsigned).
func TestParityPrimitives(t *testing.T) {
	corpus := testParityCorpus(t)
	counts := map[primitiveKind]int{}
	for _, row := range corpus.Primitives {
		kind := primitiveKind(row.Primitive)
		counts[kind] += 1
		raw := testUnhex(t, row.Bytes)
		want := row.Text
		if row.UnsignedText != "" {
			if kind < primitiveI8 || !strings.HasPrefix(row.Text, "-") {
				t.Fatalf("primitive %d: %s", kind, row.Text)
			}
			want = row.UnsignedText
		}
		value, err := testMetadataOf(metadataType{kind: typeDefPrimitive, primitive: kind}).decodeValue(raw, 0)
		if err != nil {
			t.Errorf("primitive %d of %s: %v", kind, row.Bytes, err)
			continue
		}
		if got := testParityText(t, value); got != want {
			t.Errorf("primitive %d of %s is %s, want %s", kind, row.Bytes, got, want)
		}
		if _, err := testMetadataOf(metadataType{kind: typeDefPrimitive, primitive: kind}).decodeValue(raw[:len(raw)-1], 0); err == nil {
			t.Errorf("primitive %d of %s: a byte short passed", kind, row.Bytes)
		}
	}
	for kind := primitiveBool; kind <= primitiveI256; kind++ {
		if counts[kind] == 0 {
			t.Errorf("no value of primitive %d", kind)
		}
	}
	// bytes that are no bool, char or Option in Rust
	for _, row := range []struct {
		kind primitiveKind
		raw  string
	}{
		{primitiveBool, "02"},
		{primitiveChar, "00d80000"}, // a surrogate
		{primitiveChar, "00001100"}, // past the last code point
	} {
		if value, err := testMetadataOf(metadataType{kind: typeDefPrimitive, primitive: row.kind}).decodeValue(testUnhex(t, row.raw), 0); err == nil {
			t.Errorf("primitive %d of %s read as %v", row.kind, row.raw, value)
		}
	}
	for _, tag := range []byte{2, 255} {
		if _, err := newScaleReader([]byte{tag}).readOption(); err == nil {
			t.Errorf("option tag %d passed", tag)
		}
	}
}

// Metadata of these types, numbered from 0.
func testMetadataOf(types ...metadataType) *Metadata {
	meta := &Metadata{types: map[uint32]*metadataType{}}
	for i := range types {
		meta.types[uint32(i)] = &types[i]
	}
	return meta
}

// The three tests named TestParityKnownDifference... pin where this package's
// decoder is known to answer unlike the runtime's, each with the input that shows
// it. Nothing the sdk signs is affected: it decodes no call, and writes none of
// these forms. Nothing it reads back is either. A change that closes one of these
// fails its test, and the test goes with it.

// Known difference: a signed integer reads as the unsigned one with the same
// bits, where GSRPC reads its sign. Of what the sdk decodes, only the event
// SubtensorModule.AlphaSigmoidSteepnessSet has one, and the sdk does not use that
// event.
func TestParityKnownDifferenceSignedIntegerReadsUnsigned(t *testing.T) {
	for _, row := range []struct {
		primitive primitiveKind
		raw       string
		want      uint64
	}{
		{primitiveI8, "ff", math.MaxUint8},
		{primitiveI16, "feff", math.MaxUint16 - 1},
		{primitiveI32, "00000080", 1 << 31},
		{primitiveI64, "ffffffffffffffff", math.MaxUint64},
	} {
		value, err := testMetadataOf(metadataType{kind: typeDefPrimitive, primitive: row.primitive}).decodeValue(testUnhex(t, row.raw), 0)
		if err != nil || value != row.want {
			t.Errorf("%s as a signed integer of primitive %d read as %v, %v, want %d", row.raw, row.primitive, value, err, row.want)
		}
	}
}

// Known difference: Compact<()> is no bytes in a runtime. Here it reads as a
// compact integer. Only the Index arm of a call's MultiAddress has one. What a
// runtime does with it is from knowledge of the format: no test here runs a
// runtime, and GSRPC has no Compact<()>.
func TestParityKnownDifferenceCompactUnitReadsAnInteger(t *testing.T) {
	unit := testMetadataOf(metadataType{kind: typeDefCompact, elem: 1}, metadataType{kind: typeDefTuple})
	if value, err := unit.decodeValue(nil, 0); !errors.Is(err, errScaleTruncated) {
		t.Errorf("Compact<()> from no bytes read as %v, %v", value, err)
	}
	if value, err := unit.decodeValue([]byte{0x08}, 0); err != nil || value != uint64(2) {
		t.Errorf("Compact<()> from 08 read as %v, %v, want the integer 2", value, err)
	}
}

// Known difference: a runtime refuses a compact integer in a longer form than it
// needs. GSRPC and this package take it at the value it says, which a node could
// have sent in the short form. What a runtime does with it is from knowledge of
// the format: no test here runs a runtime.
func TestParityKnownDifferenceLongFormCompactTaken(t *testing.T) {
	for _, row := range []struct {
		raw  string
		want uint64
	}{
		{"0100", 0},
		{"fd00", 63},
		{"02000000", 0},
		{"feff0000", 16383},
		{"0300000000", 0},
		{"03ffffff3f", 1<<30 - 1},
		{"070000000000", 0},
		{"17010000000000000000", 1},
	} {
		got, err := newScaleReader(testUnhex(t, row.raw)).readCompact()
		if err != nil || got != row.want {
			t.Errorf("%s read as %d, %v, want %d", row.raw, got, err, row.want)
		}
		if short := appendCompact(nil, row.want); len(row.raw) <= 2*len(short) {
			t.Errorf("CONTROL FAILED: %s is not a long form of %d", row.raw, row.want)
		}
	}
}

// Compact integers, written and read, are GSRPC's to the byte: the edges of each
// mode, random values of every width, and arbitrary bytes, which both take or
// both refuse.
func TestParityCompact(t *testing.T) {
	corpus := testParityCorpus(t)
	past64 := 0
	for _, row := range corpus.Compacts {
		want, ok := new(big.Int).SetString(row.Value, 10)
		if !ok {
			t.Fatal(row.Value)
		}
		raw := testUnhex(t, row.Bytes)
		got, err := newScaleReader(raw).readCompactBig()
		if err != nil || got.Cmp(want) != 0 {
			t.Errorf("%s read as %v, %v, want %s", row.Bytes, got, err, row.Value)
		}
		for length := range raw {
			if _, err := newScaleReader(raw[:length]).readCompactBig(); !errors.Is(err, errScaleTruncated) {
				t.Errorf("the first %d bytes of %s: %v", length, row.Bytes, err)
			}
		}
		small, err := newScaleReader(raw).readCompact()
		if !want.IsUint64() {
			past64 += 1
			if !errors.Is(err, errScaleOverflow) {
				t.Errorf("%s read as the uint64 %d, %v", row.Bytes, small, err)
			}
			continue
		}
		if err != nil || small != want.Uint64() {
			t.Errorf("%s read as the uint64 %d, %v, want %s", row.Bytes, small, err, row.Value)
		}
		if written := appendCompact([]byte{0xaa}, want.Uint64()); hex.EncodeToString(written) != "aa"+row.Bytes {
			t.Errorf("%s written as %x, want %s after the byte before it", row.Value, written, row.Bytes)
		}
	}
	if past64 == 0 || len(corpus.Compacts)-past64 < 100 {
		t.Errorf("%d compacts, %d past 64 bits", len(corpus.Compacts), past64)
	}
	refused := 0
	for _, row := range corpus.CompactReads {
		reader := newScaleReader(testUnhex(t, row.Bytes))
		value, err := reader.readCompactBig()
		if row.Value == "" {
			refused += 1
			if err == nil {
				t.Errorf("%s read as %s, GSRPC refuses it", row.Bytes, value)
			}
			continue
		}
		if err != nil || value.String() != row.Value || reader.pos != row.Taken {
			t.Errorf("%s read as %v from %d bytes, %v, want %s from %d", row.Bytes, value, reader.pos, err, row.Value, row.Taken)
		}
	}
	if refused == 0 || refused == len(corpus.CompactReads) {
		t.Errorf("%d of %d reads refused", refused, len(corpus.CompactReads))
	}
}

// The compact integer again, from the format's text with math/big: the low two
// bits are the mode, and the rest is the value, or the count of bytes past four
// that hold it.
func testReferenceCompact(value *big.Int) []byte {
	littleEndian := func(number *big.Int, length int) []byte {
		out := number.FillBytes(make([]byte, length))
		slices.Reverse(out)
		return out
	}
	for mode, length := range []int{1, 2, 4} {
		if value.BitLen() <= 8*length-2 {
			shifted := new(big.Int).Lsh(value, 2)
			return littleEndian(shifted.Add(shifted, big.NewInt(int64(mode))), length)
		}
	}
	length := (value.BitLen() + 7) / 8
	return append([]byte{byte(4*(length-4) + 3)}, littleEndian(value, length)...)
}

func TestParityCompactRandom(t *testing.T) {
	random := testParityRandom(t)
	for range 20000 {
		value := random.Uint64() >> random.IntN(64)
		want := testReferenceCompact(new(big.Int).SetUint64(value))
		if got := appendCompact(nil, value); !bytes.Equal(got, want) {
			t.Fatalf("%d written as %x, want %x", value, got, want)
		}
		if got, err := newScaleReader(want).readCompact(); err != nil || got != value {
			t.Fatalf("%x read as %d, %v, want %d", want, got, err, value)
		}
	}
	for range 2000 {
		raw := make([]byte, 1+random.IntN(67))
		for i := range raw {
			raw[i] = byte(random.Uint32())
		}
		value := new(big.Int).SetBytes(raw)
		encoded := testReferenceCompact(value)
		reader := newScaleReader(append(slices.Clone(encoded), raw...))
		got, err := reader.readCompactBig()
		if err != nil || got.Cmp(value) != 0 || reader.pos != len(encoded) {
			t.Fatalf("%x read as %v from %d bytes, %v, want %s", encoded, got, reader.pos, err, value)
		}
	}
}

// The vectors GSRPC's own codec tests publish for what Rust's parity-scale-codec
// writes (scale/codec_test.go at v4.2.2-0.20240919131012-e3b938563803, Apache
// 2.0): TestCompactIntegersEncodedAsExpected, TestSliceOfBytesEncodedAsExpected,
// TestSliceOfInt16EncodedAsExpected, TestSliceOfStringEncodedAsExpected and
// TestSliceOfOptionInt8EncodedAsExpected.
func TestParityPublishedScaleVectors(t *testing.T) {
	plain := func(value string) string {
		return strings.ReplaceAll(value, " ", "")
	}
	for _, row := range []struct {
		value uint64
		want  string
	}{
		{0, "00"},
		{63, "fc"},
		{64, "01 01"},
		{16383, "fd ff"},
		{16384, "02 00 01 00"},
		{1073741823, "fe ff ff ff"},
		{1073741824, "03 00 00 00 40"},
		{1<<32 - 1, "03 ff ff ff ff"},
		{1 << 32, "07 00 00 00 00 01"},
		{1 << 40, "0b 00 00 00 00 00 01"},
		{1 << 48, "0f 00 00 00 00 00 00 01"},
		{1<<56 - 1, "0f ff ff ff ff ff ff ff"},
		{1 << 56, "13 00 00 00 00 00 00 00 01"},
		{math.MaxUint64, "13 ff ff ff ff ff ff ff ff"},
	} {
		if got := hex.EncodeToString(appendCompact(nil, row.value)); got != plain(row.want) {
			t.Errorf("compact %d is %s, want %s", row.value, got, row.want)
		}
		if got, err := newScaleReader(testUnhex(t, plain(row.want))).readCompact(); err != nil || got != row.value {
			t.Errorf("compact %s is %d, %v, want %d", row.want, got, err, row.value)
		}
	}
	meta := testMetadataOf(
		metadataType{kind: typeDefPrimitive, primitive: primitiveStr},
		metadataType{kind: typeDefSequence, elem: 0},
		metadataType{kind: typeDefPrimitive, primitive: primitiveI16},
		metadataType{kind: typeDefSequence, elem: 2},
		metadataType{kind: typeDefPrimitive, primitive: primitiveI8},
		metadataType{path: []string{"Option"}, kind: typeDefVariant, variants: []metadataVariant{{name: "None", index: 0}, {name: "Some", index: 1, fields: []metadataField{{ty: 4}}}}},
		metadataType{kind: typeDefSequence, elem: 5},
		metadataType{kind: typeDefPrimitive, primitive: primitiveU8},
		metadataType{kind: typeDefSequence, elem: 7},
	)
	texts := func(values ...string) string {
		for i, value := range values {
			values[i] = "s" + hex.EncodeToString([]byte(value))
		}
		return "[" + strings.Join(values, ",") + "]"
	}
	for _, row := range []struct {
		name string
		id   uint32
		raw  string
		want string
	}{
		{"vec of bytes", 8, "28 00 01 01 02 03 05 08 0d 15 22", "x000101020305080d1522"},
		{
			"vec of strings", 1,
			"10 18 48 61 6d 6c 65 74 50 d0 92 d0 be d0 b9 d0 bd d0 b0 20 d0 " +
				"b8 20 d0 bc d0 b8 d1 80 30 e4 b8 89 e5 9b bd e6 bc 94 e4 b9 89 bc d8 a3 d9 8e d9 84 d9 92 " +
				"d9 81 20 d9 84 d9 8e d9 8a d9 92 d9 84 d9 8e d8 a9 20 d9 88 d9 8e d9 84 d9 8e d9 8a d9 92 " +
				"d9 84 d9 8e d8 a9 e2 80 8e",
			texts("Hamlet", "Война и мир", "三国演义",
				"\u0623\u064e\u0644\u0652\u0641 \u0644\u064e\u064a\u0652\u0644\u064e\u0629 \u0648\u064e\u0644\u064e\u064a\u0652\u0644\u064e\u0629\u200e"),
		},
		// 0, 1, -1, 2, -2, 3, -3, read unsigned (TestParityKnownDifferenceSignedIntegerReadsUnsigned)
		{"vec of i16", 3, "1c 00 00 01 00 ff ff 02 00 fe ff 03 00 fd ff", "[0,1,65535,2,65534,3,65533]"},
		// Some(1), Some(-1), None, the same
		{"vec of options", 6, "0c 01 01 01 ff 00", "[Some#1{=1},Some#1{=255},None#0{}]"},
	} {
		value, err := meta.decodeValue(testUnhex(t, plain(row.raw)), row.id)
		if err != nil {
			t.Errorf("%s: %v", row.name, err)
			continue
		}
		if got := testParityText(t, value); got != row.want {
			t.Errorf("%s is %s, want %s", row.name, got, row.want)
		}
	}
}

// Each call, with its extensions and envelope, is byte for byte the one GSRPC
// encodes from the same metadata: the call, the signing payload, the signed
// extrinsic, the unsigned one for a fee quote and the hash. The signature in it
// is curve25519-voi's over GSRPC's payload, and verifies over this package's.
func TestParityExtrinsics(t *testing.T) {
	corpus := testParityCorpus(t)
	meta := runtime486Metadata(t)
	counts := map[string]int{}
	for i, row := range corpus.Extrinsics {
		counts[row.Call] += 1
		var call *Call
		var err error
		switch row.Call {
		case "SubtensorModule.remove_stake_limit":
			call, err = NewRemoveStakeLimit(testHash32(t, row.Hotkey), row.Netuid, row.AmountRao, row.LimitRao)
		case "SubtensorModule.register_limit":
			call, err = NewRegisterLimit(row.Netuid, testHash32(t, row.Hotkey), row.LimitRao)
		case "Commitments.set_commitment":
			call, err = NewSetFleetCommitment(row.Netuid, testHash32(t, row.CommitmentHash))
		default:
			t.Fatalf("no inputs for %s", row.Call)
		}
		if err != nil {
			t.Fatalf("%d: %v", i, err)
		}
		if call.Name() != row.Call {
			t.Errorf("%d: the call is %s, want %s", i, call.Name(), row.Call)
		}
		signerKey := testHash32(t, row.Signer)
		prepared, err := Prepare(meta, SigningContext{
			GenesisHash:        testHash32(t, row.Genesis),
			SpecVersion:        row.SpecVersion,
			TransactionVersion: row.TransactionVersion,
			BirthBlockNumber:   row.BirthBlock,
			BirthBlockHash:     testHash32(t, row.BirthHash),
			Nonce:              row.Nonce,
		}, signerKey, call)
		if err != nil {
			t.Fatalf("%d: %v", i, err)
		}
		signer := &testSigner{public: signerKey, sig: [64]byte(testUnhex(t, row.Signature))}
		signed, err := prepared.Sign(signer)
		if err != nil {
			t.Fatalf("%d: %v", i, err)
		}
		if len(signer.payloads) != 1 {
			t.Fatalf("%d: the key signed %d times", i, len(signer.payloads))
		}
		for _, part := range []struct {
			name string
			got  []byte
			want string
		}{
			{"call", call.encode(), row.CallBytes},
			{"payload", prepared.SigningPayload(), row.Payload},
			{"what the key signs", signer.payloads[0], row.Payload},
			{"extrinsic", signed.Raw, row.Extrinsic},
			{"extrinsic for a fee", prepared.UnsignedForFee(), row.ForFee},
			{"hash", signed.Hash[:], row.Blake2b256},
		} {
			if got := hex.EncodeToString(part.got); got != part.want {
				t.Errorf("%d: %s of %s\n got %s\nwant %s", i, part.name, row.Call, got, part.want)
			}
		}
		if !testParityVerify(t, signerKey, signer.payloads[0], signer.sig) {
			t.Errorf("%d: the signature does not verify over the payload", i)
		}
	}
	for _, name := range []string{"SubtensorModule.remove_stake_limit", "SubtensorModule.register_limit", "Commitments.set_commitment"} {
		if counts[name] < 20 {
			t.Errorf("%d extrinsics of %s", counts[name], name)
		}
	}
}

func testParityVerify(t *testing.T, public [32]byte, payload []byte, signature [64]byte) bool {
	t.Helper()
	publicKey, err := schnorrkel.NewPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	decoded := &schnorrkel.Signature{}
	if err := decoded.Decode(signature); err != nil {
		t.Fatal(err)
	}
	ok, err := publicKey.Verify(decoded, schnorrkel.NewSigningContext([]byte("substrate"), payload))
	return err == nil && ok
}

// A payload is signed as it is up to 256 bytes and by its blake2b-256 past that.
// Each signature here is one GSRPC accepts for the whole payload, under its own
// copy of the rule. However the payload splits into call, extras and implicit
// values, the bytes are the same.
func TestParityLongPayloads(t *testing.T) {
	corpus := testParityCorpus(t)
	random := testParityRandom(t)
	lengths := []int{}
	for _, row := range corpus.LongPayloads {
		payload := testUnhex(t, row.Payload)
		lengths = append(lengths, len(payload))
		public := testHash32(t, row.Signer)
		signature := [64]byte(testUnhex(t, row.Signature))
		first := random.IntN(len(payload) + 1)
		second := first + random.IntN(len(payload)-first+1)
		prepared := &Prepared{signer: public, call: payload[:first], extra: payload[first:second], additional: payload[second:]}
		if !testParityVerify(t, public, prepared.SigningPayload(), signature) {
			t.Errorf("%d bytes: GSRPC's signature does not verify over what this package signs", len(payload))
		}
		if 256 < len(payload) && testParityVerify(t, public, payload, signature) {
			t.Errorf("%d bytes: CONTROL FAILED: the signature is over the whole payload", len(payload))
		}
	}
	for _, length := range []int{0, 255, 256, 257} {
		if !slices.Contains(lengths, length) {
			t.Errorf("no payload of %d bytes", length)
		}
	}
}

// Every storage key the sdk reads is the one GSRPC makes from the metadata's own
// hashers: twox128 of the pallet and the entry, then identity, blake2_128 concat
// or twox64 concat of each argument.
func TestParityStorageKeys(t *testing.T) {
	corpus := testParityCorpus(t)
	counts := map[string]int{}
	for _, row := range corpus.StorageKeys {
		name := row.Pallet + "." + row.Item
		counts[name] += 1
		account := [32]byte{}
		netuid := uint16(0)
		for _, arg := range row.Args {
			switch raw := testUnhex(t, arg); len(raw) {
			case 2:
				netuid = binary.LittleEndian.Uint16(raw)
			case 32:
				account = [32]byte(raw)
			default:
				t.Fatalf("an argument of %d bytes", len(raw))
			}
		}
		got := ""
		switch name {
		case "System.Events":
			got = storageKey(storageSystemEvents, nil)
		case "System.Account":
			got = accountStorageKey(account)
		case "SubtensorModule.Burn":
			got = storageKey(storageSubtensorBurn, binary.LittleEndian.AppendUint16(nil, netuid))
		case "SubtensorModule.NominatorMinRequiredStake":
			got = storageKey(storageSubtensorNominatorMinimum, nil)
		case "SubtensorModule.Uids":
			got = uidsStorageKey(netuid, account)
		case "SubtensorModule.Owner":
			got = ownerStorageKey(account)
		case "SubtensorModule.NetworkRegistrationAllowed":
			got = registrationAllowedStorageKey(netuid)
		case "Commitments.CommitmentOf":
			got = commitmentOfStorageKey(netuid, account)
		default:
			t.Fatalf("no key for %s", name)
		}
		if got != "0x"+row.Key {
			t.Errorf("%s of %v\n got %s\nwant 0x%s", name, row.Args, got, row.Key)
		}
	}
	if len(counts) != 8 {
		t.Errorf("keys of %v", counts)
	}
}

// A hotkey's stake and a fee quote, the two runtime API answers this package
// reads by hand, are what GSRPC wrote. None reads with a byte more or fewer.
func TestParityRuntimeApiAnswers(t *testing.T) {
	corpus := testParityCorpus(t)
	if len(corpus.StakeInfos) < 20 || len(corpus.FeeQuotes) < 20 {
		t.Fatalf("%d stakes, %d fees", len(corpus.StakeInfos), len(corpus.FeeQuotes))
	}
	for _, row := range corpus.StakeInfos {
		hotkey, coldkey := testHash32(t, row.Hotkey), testHash32(t, row.Coldkey)
		raw := testUnhex(t, row.Bytes)
		read := func(raw []byte) (uint64, error) {
			return parseStakeInfo(raw, hotkey, coldkey, row.Netuid)
		}
		if stake, err := read(raw); err != nil || stake != row.Stake {
			t.Errorf("%s is a stake of %d, %v, want %d", row.Bytes, stake, err, row.Stake)
		}
		if _, err := read(append(slices.Clone(raw), 0)); err == nil {
			t.Errorf("%s: a trailing byte passed", row.Bytes)
		}
		for length := range raw {
			if _, err := read(raw[:length]); err == nil {
				t.Errorf("%s: the first %d bytes passed", row.Bytes, length)
			}
		}
		if !row.Present {
			continue
		}
		if _, err := parseStakeInfo(raw, coldkey, hotkey, row.Netuid); err == nil {
			t.Errorf("%s: passed for the accounts swapped", row.Bytes)
		}
		if _, err := parseStakeInfo(raw, hotkey, coldkey, row.Netuid+1); err == nil {
			t.Errorf("%s: passed for another subnet", row.Bytes)
		}
	}
	for _, row := range corpus.FeeQuotes {
		raw := testUnhex(t, row.Bytes)
		if fee, err := parseFeeQuote(raw); err != nil || fee != row.Fee {
			t.Errorf("%s is a fee of %d, %v, want %d", row.Bytes, fee, err, row.Fee)
		}
		if _, err := parseFeeQuote(append(slices.Clone(raw), 0)); err == nil {
			t.Errorf("%s: a trailing byte passed", row.Bytes)
		}
		for length := range raw {
			if _, err := parseFeeQuote(raw[:length]); err == nil {
				t.Errorf("%s: the first %d bytes passed", row.Bytes, length)
			}
		}
	}
}

// How a runtime reads an era: two bytes, little endian, with the period's power
// of two in the low four bits and the phase above them, and the block it is born
// at from any block of it. Written from knowledge of the format, apart from this
// package's encoder: GSRPC carries the two bytes and does not work them out.
// TestEncodeMortalEra holds that encoder to py-scale-codec and to real extrinsics.
func testReferenceEra(encoded [2]byte, current uint64) (period uint64, birth uint64, death uint64, err error) {
	value := uint64(encoded[0]) + uint64(encoded[1])<<8
	period = 2 << (value % 16)
	quantizeFactor := max(period>>12, 1)
	phase := (value >> 4) * quantizeFactor
	if encoded[0] == 0 || period < 4 || period <= phase {
		return 0, 0, 0, errors.New("invalid period and phase")
	}
	birth = (max(current, phase)-phase)/period*period + phase
	return period, birth, birth + period, nil
}

// The era this package writes is one the runtime reads back as born at the
// block given and dead a period later, seen from any block of the era.
func TestParityEra(t *testing.T) {
	random := testParityRandom(t)
	check := func(period uint64, current uint64) {
		encoded, err := EncodeMortalEra(period, current)
		if err != nil {
			t.Fatalf("period %d at %d: %v", period, current, err)
		}
		for _, seen := range []uint64{current, current + random.Uint64N(period), current + period - 1} {
			gotPeriod, birth, death, err := testReferenceEra(encoded, seen)
			if err != nil || gotPeriod != period || birth != current || death != current+period {
				t.Fatalf("period %d at %d is %x, which at %d is period %d, %d to %d, %v", period, current, encoded, seen, gotPeriod, birth, death, err)
			}
		}
	}
	for period := uint64(4); period <= 4096; period *= 2 {
		// every phase
		for phase := range period {
			check(period, phase)
			check(period, (random.Uint64()>>1)/period*period+phase)
		}
	}
	// no other period has an encoding here, so none is rounded to one
	for range 2000 {
		period := random.Uint64() >> random.IntN(64)
		_, err := EncodeMortalEra(period, random.Uint64())
		valid := 4 <= period && period <= 4096 && new(big.Int).SetUint64(period).TrailingZeroBits()+1 == uint(new(big.Int).SetUint64(period).BitLen())
		if (err == nil) != valid {
			t.Fatalf("period %d: %v", period, err)
		}
	}
}
