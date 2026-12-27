//go:build ignore

// Writes parity-corpus.json.gz.base64 and sr25519-parity-corpus.json: what two
// libraries the sdk does not link make of random and edge inputs, for the parity
// tests to hold the sdk's own code to. It imports nothing of the sdk.
//
//   - SCALE, metadata, storage keys, calls, signing payloads and extrinsics come
//     from github.com/centrifuge/go-substrate-rpc-client/v4 (GSRPC), as the sn
//     repository vendors it.
//   - sr25519 keys, signatures and verdicts come from
//     github.com/oasisprotocol/curve25519-voi, which shares no code with the
//     sdk's go-schnorrkel: its own curve, scalar and transcript.
//
// The seed is fixed, so a run writes the same bytes. Run it from the sn
// repository, whose go.mod has both libraries:
//
//	go run ../sdk/internal/subtensor/testdata/gen_parity_corpus.go ../sdk
package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"math/big"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/centrifuge/go-substrate-rpc-client/v4/hash"
	"github.com/centrifuge/go-substrate-rpc-client/v4/scale"
	"github.com/centrifuge/go-substrate-rpc-client/v4/signature"
	"github.com/centrifuge/go-substrate-rpc-client/v4/types"
	"github.com/centrifuge/go-substrate-rpc-client/v4/types/codec"
	"github.com/centrifuge/go-substrate-rpc-client/v4/types/extrinsic"
	"github.com/centrifuge/go-substrate-rpc-client/v4/types/extrinsic/extensions"
	"github.com/oasisprotocol/curve25519-voi/primitives/sr25519"
)

const corpusSeed = 20261218

const (
	// a value deeper than this takes the shallowest form its type has
	valueDepth = 6
	// a longer encoding leaves its type out of the corpus
	maxValueBytes = 400
)

type compactCase struct {
	Value string `json:"value"`
	Bytes string `json:"bytes"`
}

// What the decoder makes of any bytes: the value and the bytes it took, or a
// refusal.
type compactReadCase struct {
	Bytes string `json:"bytes"`
	Value string `json:"value,omitempty"`
	Taken int    `json:"taken,omitempty"`
}

type valueCase struct {
	Type  int64  `json:"type"`
	Bytes string `json:"bytes"`
	Text  string `json:"text"`
	// the text with each signed integer read as the unsigned one with the same
	// bits, when that is another text
	UnsignedText string `json:"unsigned_text,omitempty"`
}

// A value of one primitive, by scale-info's number for it.
type primitiveCase struct {
	Primitive    uint8  `json:"primitive"`
	Bytes        string `json:"bytes"`
	Text         string `json:"text"`
	UnsignedText string `json:"unsigned_text,omitempty"`
}

type extrinsicCase struct {
	Call               string `json:"call"`
	Hotkey             string `json:"hotkey,omitempty"`
	Netuid             uint16 `json:"netuid"`
	AmountRao          uint64 `json:"amount_rao,omitempty"`
	LimitRao           uint64 `json:"limit_rao,omitempty"`
	CommitmentHash     string `json:"commitment_hash,omitempty"`
	Genesis            string `json:"genesis"`
	SpecVersion        uint32 `json:"spec_version"`
	TransactionVersion uint32 `json:"transaction_version"`
	BirthBlock         uint64 `json:"birth_block"`
	BirthHash          string `json:"birth_hash"`
	Nonce              uint32 `json:"nonce"`
	Signer             string `json:"signer"`
	Signature          string `json:"signature"`

	CallBytes  string `json:"call_bytes"`
	Payload    string `json:"payload"`
	Extrinsic  string `json:"extrinsic"`
	ForFee     string `json:"for_fee"`
	Blake2b256 string `json:"blake2b_256"`
}

// A payload of each length about the 256-byte rule, and a signature GSRPC
// accepts for it: over the bytes themselves up to 256, over their hash past that.
type longPayloadCase struct {
	Payload   string `json:"payload"`
	Signer    string `json:"signer"`
	Signature string `json:"signature"`
}

type storageKeyCase struct {
	Pallet string   `json:"pallet"`
	Item   string   `json:"item"`
	Args   []string `json:"args"`
	Key    string   `json:"key"`
}

type stakeInfoCase struct {
	Hotkey  string `json:"hotkey"`
	Coldkey string `json:"coldkey"`
	Netuid  uint16 `json:"netuid"`
	Present bool   `json:"present"`
	Stake   uint64 `json:"stake"`
	Bytes   string `json:"bytes"`
}

type feeQuoteCase struct {
	Fee   uint64 `json:"fee"`
	Bytes string `json:"bytes"`
}

type corpus struct {
	Generator      string            `json:"generator"`
	Seed           uint64            `json:"seed"`
	MetadataSha256 string            `json:"metadata_sha256"`
	Metadata       map[string]string `json:"metadata_digests"`
	MetadataLines  map[string]int    `json:"metadata_lines"`
	Compacts       []compactCase     `json:"compacts"`
	CompactReads   []compactReadCase `json:"compact_reads"`
	Values         []valueCase       `json:"values"`
	Primitives     []primitiveCase   `json:"primitives"`
	Extrinsics     []extrinsicCase   `json:"extrinsics"`
	LongPayloads   []longPayloadCase `json:"long_payloads"`
	StorageKeys    []storageKeyCase  `json:"storage_keys"`
	StakeInfos     []stakeInfoCase   `json:"stake_infos"`
	FeeQuotes      []feeQuoteCase    `json:"fee_quotes"`
}

type keyCase struct {
	MiniSecret string `json:"mini_secret"`
	Secret     string `json:"secret"`
	Public     string `json:"public"`
}

type signatureCase struct {
	Name      string `json:"name"`
	Public    string `json:"public"`
	Message   string `json:"message"`
	Signature string `json:"signature"`
	Valid     bool   `json:"valid"`
}

type signatureCorpus struct {
	Generator  string          `json:"generator"`
	Seed       uint64          `json:"seed"`
	Context    string          `json:"context"`
	Keys       []keyCase       `json:"keys"`
	Signatures []signatureCase `json:"signatures"`
}

func check(err error) {
	if err != nil {
		log.Panic(err)
	}
}

func must[T any](value T, err error) T {
	check(err)
	return value
}

// Every type of the metadata, read and written by GSRPC's registry and codec.
type registry struct {
	meta     *types.Metadata
	v14      *types.MetadataV14
	random   *rand.Rand
	minDepth map[int64]int
	zeroSize map[int64]bool
	// read signed integers as the unsigned ones with the same bits
	unsigned bool
}

func (self *registry) lookup(id int64) *types.Si1Type {
	ty, ok := self.v14.EfficientLookup[id]
	if !ok {
		log.Panicf("no type %d", id)
	}
	return ty
}

func fieldIds(fields []types.Si1Field) []int64 {
	out := []int64{}
	for _, field := range fields {
		out = append(out, field.Type.Int64())
	}
	return out
}

// measure finds the shallowest form of each type, so that a recursive type ends,
// and the types whose encoding is empty.
func (self *registry) measure() {
	const unknown = math.MaxInt32
	depthOf := func(ids []int64) int {
		deepest := 0
		for _, id := range ids {
			depth, ok := self.minDepth[id]
			if !ok {
				return unknown
			}
			deepest = max(deepest, depth+1)
		}
		return deepest
	}
	self.minDepth = map[int64]int{}
	for changed := true; changed; {
		changed = false
		for id, ty := range self.v14.EfficientLookup {
			depth := 0
			switch def := ty.Def; {
			case def.IsComposite:
				depth = depthOf(fieldIds(def.Composite.Fields))
			case def.IsVariant:
				depth = unknown
				for _, variant := range def.Variant.Variants {
					depth = min(depth, depthOf(fieldIds(variant.Fields)))
				}
			case def.IsArray:
				depth = depthOf([]int64{def.Array.Type.Int64()})
			case def.IsTuple:
				ids := []int64{}
				for _, elem := range def.Tuple {
					ids = append(ids, elem.Int64())
				}
				depth = depthOf(ids)
			}
			if known, ok := self.minDepth[id]; depth != unknown && (!ok || depth < known) {
				self.minDepth[id] = depth
				changed = true
			}
		}
	}
	self.zeroSize = map[int64]bool{}
	for changed := true; changed; {
		changed = false
		for id, ty := range self.v14.EfficientLookup {
			zero := false
			switch def := ty.Def; {
			case def.IsComposite:
				zero = !slices.ContainsFunc(fieldIds(def.Composite.Fields), func(id int64) bool { return !self.zeroSize[id] })
			case def.IsArray:
				zero = def.Array.Len == 0 || self.zeroSize[def.Array.Type.Int64()]
			case def.IsTuple:
				zero = !slices.ContainsFunc(def.Tuple, func(elem types.Si1LookupTypeID) bool { return !self.zeroSize[elem.Int64()] })
			}
			if zero && !self.zeroSize[id] {
				self.zeroSize[id] = true
				changed = true
			}
		}
	}
}

func (self *registry) isU8(id int64) bool {
	for {
		ty := self.lookup(id)
		switch {
		case ty.Def.IsComposite && len(ty.Def.Composite.Fields) == 1:
			id = ty.Def.Composite.Fields[0].Type.Int64()
		case ty.Def.IsTuple && len(ty.Def.Tuple) == 1:
			id = ty.Def.Tuple[0].Int64()
		default:
			return ty.Def.IsPrimitive && ty.Def.Primitive.Si0TypeDefPrimitive == types.IsU8
		}
	}
}

// The bits of the integer a compact holds.
func (self *registry) compactBits(id int64) int {
	for {
		ty := self.lookup(id)
		switch {
		case ty.Def.IsComposite && len(ty.Def.Composite.Fields) == 1:
			id = ty.Def.Composite.Fields[0].Type.Int64()
		case ty.Def.IsTuple && len(ty.Def.Tuple) == 1:
			id = ty.Def.Tuple[0].Int64()
		case ty.Def.IsPrimitive:
			bits := map[types.Si0TypeDefPrimitive]int{types.IsU8: 8, types.IsU16: 16, types.IsU32: 32, types.IsU64: 64, types.IsU128: 128}[ty.Def.Primitive.Si0TypeDefPrimitive]
			if bits == 0 {
				log.Panicf("a compact of primitive %d", ty.Def.Primitive.Si0TypeDefPrimitive)
			}
			return bits
		default:
			// Compact<()>, which GSRPC has no form of
			panic(errNoValue)
		}
	}
}

// An unsigned integer of at most so many bits, often at a boundary.
func randomUint(random *rand.Rand, bits int) *big.Int {
	limit := new(big.Int).Lsh(big.NewInt(1), uint(bits))
	var value *big.Int
	switch random.IntN(4) {
	case 0:
		value = big.NewInt(int64(random.IntN(3)))
	case 1:
		// the largest, or one or two under it
		value = new(big.Int).Sub(limit, big.NewInt(int64(1+random.IntN(3))))
	default:
		// any width under the limit
		value = new(big.Int)
		for range 4 {
			value.Lsh(value, 64)
			value.Or(value, new(big.Int).SetUint64(random.Uint64()))
		}
		value.Rsh(value, uint(256-bits+random.IntN(bits)))
	}
	return value.Mod(value, limit)
}

func randomBytes(random *rand.Rand, count int) []byte {
	out := make([]byte, count)
	for i := range out {
		out[i] = byte(random.Uint32())
	}
	return out
}

func randomBytes32(random *rand.Rand) [32]byte {
	return [32]byte(randomBytes(random, 32))
}

func randomText(random *rand.Rand) string {
	letters := []rune("aZ09 _\n\"\\éЖ三🜂\x00")
	out := []rune{}
	for range random.IntN(40) {
		out = append(out, letters[random.IntN(len(letters))])
	}
	return string(out)
}

// The value's text: how both sides write a value down to compare it. A
// single-field composite and a one-element tuple are their element, as the sdk
// decodes them.
func fieldsText(fields []types.Si1Field, texts []string) string {
	parts := []string{}
	for i, field := range fields {
		parts = append(parts, string(field.Name)+"="+texts[i])
	}
	return "{" + strings.Join(parts, ",") + "}"
}

// write encodes one random value of the type with GSRPC's encoder.
func (self *registry) write(encoder *scale.Encoder, id int64, depth int) string {
	ty := self.lookup(id)
	fields := func(fields []types.Si1Field) []string {
		texts := []string{}
		for _, field := range fields {
			texts = append(texts, self.write(encoder, field.Type.Int64(), depth+1))
		}
		return texts
	}
	switch def := ty.Def; {
	case def.IsComposite:
		texts := fields(def.Composite.Fields)
		if len(texts) == 1 {
			return texts[0]
		}
		return fieldsText(def.Composite.Fields, texts)
	case def.IsVariant:
		choices := def.Variant.Variants
		if valueDepth < depth {
			shallowest := self.minDepth[id]
			choices = slices.DeleteFunc(slices.Clone(choices), func(variant types.Si1Variant) bool {
				return slices.ContainsFunc(fieldIds(variant.Fields), func(id int64) bool {
					depth, ok := self.minDepth[id]
					return !ok || shallowest < depth+1
				})
			})
		}
		if len(choices) == 0 {
			panic(errNoValue)
		}
		variant := choices[self.random.IntN(len(choices))]
		check(encoder.Encode(variant.Index))
		return fmt.Sprintf("%s#%d%s", variant.Name, variant.Index, fieldsText(variant.Fields, fields(variant.Fields)))
	case def.IsSequence:
		elem := def.Sequence.Type.Int64()
		if self.isU8(elem) {
			raw := randomBytes(self.random, []int{0, 1, 32, 63, 64, 65}[self.random.IntN(6)])
			check(encoder.Encode(raw))
			return "x" + hex.EncodeToString(raw)
		}
		count := self.random.IntN(4)
		if valueDepth < depth || self.zeroSize[elem] {
			count = 0
		}
		check(encoder.EncodeUintCompact(*big.NewInt(int64(count))))
		texts := []string{}
		for range count {
			texts = append(texts, self.write(encoder, elem, depth+1))
		}
		return "[" + strings.Join(texts, ",") + "]"
	case def.IsArray:
		elem, count := def.Array.Type.Int64(), int(def.Array.Len)
		if maxValueBytes < count {
			panic(errNoValue)
		}
		if self.isU8(elem) {
			raw := randomBytes(self.random, count)
			check(encoder.Write(raw))
			return "x" + hex.EncodeToString(raw)
		}
		texts := []string{}
		for range count {
			texts = append(texts, self.write(encoder, elem, depth+1))
		}
		return "[" + strings.Join(texts, ",") + "]"
	case def.IsTuple:
		texts := []string{}
		for _, elem := range def.Tuple {
			texts = append(texts, self.write(encoder, elem.Int64(), depth+1))
		}
		if len(texts) == 1 {
			return texts[0]
		}
		return "[" + strings.Join(texts, ",") + "]"
	case def.IsCompact:
		value := randomUint(self.random, self.compactBits(def.Compact.Type.Int64()))
		check(encoder.EncodeUintCompact(*value))
		return value.String()
	case def.IsPrimitive:
		return self.writePrimitive(encoder, def.Primitive.Si0TypeDefPrimitive)
	case def.IsBitSequence:
		log.Panicf("type %d is a bit sequence, which this corpus has no values of", id)
	}
	log.Panicf("type %d has no definition", id)
	return ""
}

func signed(value *big.Int, bits int) *big.Int {
	if value.Bit(bits-1) == 0 {
		return value
	}
	return new(big.Int).Sub(value, new(big.Int).Lsh(big.NewInt(1), uint(bits)))
}

func (self *registry) writePrimitive(encoder *scale.Encoder, primitive types.Si0TypeDefPrimitive) string {
	unsigned := func(bits int) *big.Int { return randomUint(self.random, bits) }
	var value any
	var number *big.Int
	switch primitive {
	case types.IsBool:
		flag := self.random.IntN(2) == 1
		check(encoder.Encode(types.NewBool(flag)))
		return fmt.Sprint(flag)
	case types.IsChar:
		letter := []rune("aЖ三🜂")[self.random.IntN(4)]
		check(encoder.Encode(types.NewU32(uint32(letter))))
		return "s" + hex.EncodeToString([]byte(string(letter)))
	case types.IsStr:
		text := randomText(self.random)
		check(encoder.Encode(types.NewText(text)))
		return "s" + hex.EncodeToString([]byte(text))
	case types.IsU8:
		number = unsigned(8)
		value = types.NewU8(uint8(number.Uint64()))
	case types.IsU16:
		number = unsigned(16)
		value = types.NewU16(uint16(number.Uint64()))
	case types.IsU32:
		number = unsigned(32)
		value = types.NewU32(uint32(number.Uint64()))
	case types.IsU64:
		number = unsigned(64)
		value = types.NewU64(number.Uint64())
	case types.IsU128:
		number = unsigned(128)
		value = types.NewU128(*number)
	case types.IsU256:
		number = unsigned(256)
		value = types.NewU256(*number)
	case types.IsI8:
		number = signed(unsigned(8), 8)
		value = types.NewI8(int8(number.Int64()))
	case types.IsI16:
		number = signed(unsigned(16), 16)
		value = types.NewI16(int16(number.Int64()))
	case types.IsI32:
		number = signed(unsigned(32), 32)
		value = types.NewI32(int32(number.Int64()))
	case types.IsI64:
		number = signed(unsigned(64), 64)
		value = types.NewI64(number.Int64())
	case types.IsI128:
		number = signed(unsigned(128), 128)
		value = types.NewI128(*number)
	case types.IsI256:
		number = signed(unsigned(256), 256)
		value = types.NewI256(*number)
	default:
		log.Panicf("primitive %d", primitive)
	}
	check(encoder.Encode(value))
	return number.String()
}

// read decodes one value of the type with GSRPC's decoder.
func (self *registry) read(decoder *scale.Decoder, id int64) string {
	ty := self.lookup(id)
	fields := func(fields []types.Si1Field) []string {
		texts := []string{}
		for _, field := range fields {
			texts = append(texts, self.read(decoder, field.Type.Int64()))
		}
		return texts
	}
	list := func(elem int64, count int) string {
		texts := []string{}
		for range count {
			texts = append(texts, self.read(decoder, elem))
		}
		return "[" + strings.Join(texts, ",") + "]"
	}
	switch def := ty.Def; {
	case def.IsComposite:
		texts := fields(def.Composite.Fields)
		if len(texts) == 1 {
			return texts[0]
		}
		return fieldsText(def.Composite.Fields, texts)
	case def.IsVariant:
		index := must(decoder.ReadOneByte())
		for _, variant := range def.Variant.Variants {
			if uint8(variant.Index) == index {
				return fmt.Sprintf("%s#%d%s", variant.Name, variant.Index, fieldsText(variant.Fields, fields(variant.Fields)))
			}
		}
		log.Panicf("type %d has no variant %d", id, index)
	case def.IsSequence:
		elem := def.Sequence.Type.Int64()
		if self.isU8(elem) {
			var raw []byte
			check(decoder.Decode(&raw))
			return "x" + hex.EncodeToString(raw)
		}
		return list(elem, int(must(decoder.DecodeUintCompact()).Uint64()))
	case def.IsArray:
		if elem := def.Array.Type.Int64(); !self.isU8(elem) {
			return list(elem, int(def.Array.Len))
		}
		raw := make([]byte, def.Array.Len)
		if len(raw) != 0 {
			check(decoder.Read(raw))
		}
		return "x" + hex.EncodeToString(raw)
	case def.IsTuple:
		texts := []string{}
		for _, elem := range def.Tuple {
			texts = append(texts, self.read(decoder, elem.Int64()))
		}
		if len(texts) == 1 {
			return texts[0]
		}
		return "[" + strings.Join(texts, ",") + "]"
	case def.IsCompact:
		return must(decoder.DecodeUintCompact()).String()
	case def.IsPrimitive:
		primitive := def.Primitive.Si0TypeDefPrimitive
		if self.unsigned {
			primitive = unsignedPrimitive(primitive)
		}
		return readPrimitive(decoder, primitive)
	}
	log.Panicf("type %d has no definition", id)
	return ""
}

func unsignedPrimitive(primitive types.Si0TypeDefPrimitive) types.Si0TypeDefPrimitive {
	if types.IsI8 <= primitive {
		return primitive - types.IsI8 + types.IsU8
	}
	return primitive
}

func readPrimitive(decoder *scale.Decoder, primitive types.Si0TypeDefPrimitive) string {
	switch primitive {
	case types.IsBool:
		var value types.Bool
		check(decoder.Decode(&value))
		return fmt.Sprint(value)
	case types.IsChar:
		var value types.U32
		check(decoder.Decode(&value))
		return "s" + hex.EncodeToString([]byte(string(rune(value))))
	case types.IsStr:
		var value types.Text
		check(decoder.Decode(&value))
		return "s" + hex.EncodeToString([]byte(value))
	case types.IsU8:
		var value types.U8
		check(decoder.Decode(&value))
		return fmt.Sprint(uint8(value))
	case types.IsU16:
		var value types.U16
		check(decoder.Decode(&value))
		return fmt.Sprint(uint16(value))
	case types.IsU32:
		var value types.U32
		check(decoder.Decode(&value))
		return fmt.Sprint(uint32(value))
	case types.IsU64:
		var value types.U64
		check(decoder.Decode(&value))
		return fmt.Sprint(uint64(value))
	case types.IsU128:
		var value types.U128
		check(decoder.Decode(&value))
		return value.String()
	case types.IsU256:
		var value types.U256
		check(decoder.Decode(&value))
		return value.String()
	case types.IsI8:
		var value types.I8
		check(decoder.Decode(&value))
		return fmt.Sprint(int8(value))
	case types.IsI16:
		var value types.I16
		check(decoder.Decode(&value))
		return fmt.Sprint(int16(value))
	case types.IsI32:
		var value types.I32
		check(decoder.Decode(&value))
		return fmt.Sprint(int32(value))
	case types.IsI64:
		var value types.I64
		check(decoder.Decode(&value))
		return fmt.Sprint(int64(value))
	case types.IsI128:
		var value types.I128
		check(decoder.Decode(&value))
		return value.String()
	case types.IsI256:
		var value types.I256
		check(decoder.Decode(&value))
		return value.String()
	}
	log.Panicf("primitive %d", primitive)
	return ""
}

func (self *registry) readAll(raw []byte, id int64) string {
	reader := bytes.NewReader(raw)
	text := self.read(scale.NewDecoder(reader), id)
	if reader.Len() != 0 {
		log.Panicf("type %d left %d bytes", id, reader.Len())
	}
	return text
}

// errNoValue says a type has no value this corpus can hold: an enum with no
// variants, or an array past the size limit.
var errNoValue = fmt.Errorf("no value")

func (self *registry) randomValue(id int64) (out valueCase, ok bool) {
	defer func() {
		if cause := recover(); cause != nil {
			if cause != errNoValue {
				panic(cause)
			}
			out, ok = valueCase{}, false
		}
	}()
	buffer := &bytes.Buffer{}
	text := self.write(scale.NewEncoder(buffer), id, 0)
	if maxValueBytes < buffer.Len() {
		return valueCase{}, false
	}
	if again := self.readAll(buffer.Bytes(), id); again != text {
		log.Panicf("type %d: GSRPC read back\n%s\nfor\n%s", id, again, text)
	}
	out = valueCase{Type: id, Bytes: hex.EncodeToString(buffer.Bytes()), Text: text}
	self.unsigned = true
	defer func() { self.unsigned = false }()
	if unsigned := self.readAll(buffer.Bytes(), id); unsigned != text {
		out.UnsignedText = unsigned
	}
	return out, true
}

// Each primitive scale-info has, whether or not this runtime uses it.
func (self *registry) primitives() []primitiveCase {
	out := []primitiveCase{}
	for primitive := types.Si0TypeDefPrimitive(types.IsBool); primitive <= types.IsI256; primitive++ {
		for range 16 {
			buffer := &bytes.Buffer{}
			text := self.writePrimitive(scale.NewEncoder(buffer), primitive)
			if again := readPrimitive(scale.NewDecoder(bytes.NewReader(buffer.Bytes())), primitive); again != text {
				log.Panicf("primitive %d: GSRPC read back %s for %s", primitive, again, text)
			}
			one := primitiveCase{Primitive: uint8(primitive), Bytes: hex.EncodeToString(buffer.Bytes()), Text: text}
			if unsigned := readPrimitive(scale.NewDecoder(bytes.NewReader(buffer.Bytes())), unsignedPrimitive(primitive)); unsigned != text {
				one.UnsignedText = unsigned
			}
			out = append(out, one)
		}
	}
	return out
}

// The metadata as text, one line for each thing the sdk reads from it.
func (self *registry) listing() map[string][]string {
	lines := map[string][]string{}
	add := func(section string, format string, args ...any) {
		lines[section] = append(lines[section], fmt.Sprintf(format, args...))
	}
	fieldList := func(fields []types.Si1Field) string {
		parts := []string{}
		for _, field := range fields {
			parts = append(parts, fmt.Sprintf("%s:%d", field.Name, field.Type.Int64()))
		}
		return "(" + strings.Join(parts, ",") + ")"
	}
	for _, entry := range self.v14.Lookup.Types {
		ty := entry.Type
		path, params := []string{}, []string{}
		for _, segment := range ty.Path {
			path = append(path, string(segment))
		}
		for _, param := range ty.Params {
			id := "-"
			if param.HasType {
				id = fmt.Sprint(param.Type.Int64())
			}
			params = append(params, string(param.Name)+":"+id)
		}
		def := ""
		switch {
		case ty.Def.IsComposite:
			def = "composite" + fieldList(ty.Def.Composite.Fields)
		case ty.Def.IsVariant:
			parts := []string{}
			for _, variant := range ty.Def.Variant.Variants {
				parts = append(parts, fmt.Sprintf("%s@%d%s", variant.Name, variant.Index, fieldList(variant.Fields)))
			}
			def = "variant(" + strings.Join(parts, ";") + ")"
		case ty.Def.IsSequence:
			def = fmt.Sprintf("sequence(%d)", ty.Def.Sequence.Type.Int64())
		case ty.Def.IsArray:
			def = fmt.Sprintf("array(%d,%d)", ty.Def.Array.Len, ty.Def.Array.Type.Int64())
		case ty.Def.IsTuple:
			parts := []string{}
			for _, elem := range ty.Def.Tuple {
				parts = append(parts, fmt.Sprint(elem.Int64()))
			}
			def = "tuple(" + strings.Join(parts, ",") + ")"
		case ty.Def.IsPrimitive:
			def = fmt.Sprintf("primitive(%d)", ty.Def.Primitive.Si0TypeDefPrimitive)
		case ty.Def.IsCompact:
			def = fmt.Sprintf("compact(%d)", ty.Def.Compact.Type.Int64())
		case ty.Def.IsBitSequence:
			def = fmt.Sprintf("bits(%d)", ty.Def.BitSequence.BitStoreType.Int64())
		default:
			log.Panicf("type %d has no definition", entry.ID.Int64())
		}
		add("types", "%d %s <%s> %s", entry.ID.Int64(), strings.Join(path, "::"), strings.Join(params, ","), def)
	}
	optionalId := func(has bool, id types.Si1LookupTypeID) string {
		if !has {
			return "-"
		}
		return fmt.Sprint(id.Int64())
	}
	for _, pallet := range self.v14.Pallets {
		add("pallets", "%d %s calls %s events %s errors %s", pallet.Index, pallet.Name,
			optionalId(pallet.HasCalls, pallet.Calls.Type), optionalId(pallet.HasEvents, pallet.Events.Type), optionalId(pallet.HasErrors, pallet.Errors.Type))
		for _, constant := range pallet.Constants {
			id := constant.Type.Int64()
			add("constants", "%s.%s %d %x", pallet.Name, constant.Name, id, []byte(constant.Value))
			add("constant values", "%s.%s %s", pallet.Name, constant.Name, self.readAll(constant.Value, id))
		}
		for _, item := range pallet.Storage.Items {
			id, key, hashers := item.Type.AsPlainType.Int64(), int64(0), []byte{}
			if item.Type.IsMap {
				id, key = item.Type.AsMap.Value.Int64(), item.Type.AsMap.Key.Int64()
				for _, hasher := range item.Type.AsMap.Hashers {
					hashers = append(hashers, must(codec.Encode(hasher))...)
				}
			}
			add("storage", "%s.%s optional %t hashers %x key %d value %d %x", pallet.Name, item.Name, item.Modifier.IsOptional, hashers, key, id, []byte(item.Fallback))
			if !item.Modifier.IsOptional {
				add("fallback values", "%s.%s %s", pallet.Name, item.Name, self.readAll(item.Fallback, id))
			}
		}
	}
	add("extrinsic", "type %d version %d", self.v14.Extrinsic.Type.Int64(), self.v14.Extrinsic.Version)
	for _, extension := range self.v14.Extrinsic.SignedExtensions {
		add("extrinsic", "%s %d %d", extension.Identifier, extension.Type.Int64(), extension.AdditionalSigned.Int64())
	}
	return lines
}

func compacts(random *rand.Rand) ([]compactCase, []compactReadCase) {
	written := []compactCase{}
	write := func(value *big.Int) []byte {
		buffer := &bytes.Buffer{}
		check(scale.NewEncoder(buffer).EncodeUintCompact(*value))
		written = append(written, compactCase{Value: value.String(), Bytes: hex.EncodeToString(buffer.Bytes())})
		return buffer.Bytes()
	}
	one := big.NewInt(1)
	for _, bits := range []uint{0, 6, 8, 14, 16, 30, 32, 40, 48, 56, 63, 64, 72, 128, 256, 528, 536} {
		edge := new(big.Int).Lsh(one, bits)
		write(new(big.Int).Sub(edge, one))
		if bits < 536 {
			write(edge)
			write(new(big.Int).Add(edge, one))
		}
	}
	for range 120 {
		write(randomUint(random, 64))
	}
	for range 30 {
		write(randomUint(random, 250))
	}
	reads := []compactReadCase{}
	read := func(raw []byte) {
		reader := bytes.NewReader(raw)
		value, err := scale.NewDecoder(reader).DecodeUintCompact()
		if err != nil {
			reads = append(reads, compactReadCase{Bytes: hex.EncodeToString(raw)})
			return
		}
		reads = append(reads, compactReadCase{Bytes: hex.EncodeToString(raw), Value: value.String(), Taken: len(raw) - reader.Len()})
	}
	read(nil)
	for _, mode := range []byte{0, 1, 2, 3} {
		for length := 1; length <= 9; length++ {
			raw := randomBytes(random, length)
			raw[0] = raw[0]&0b00001100 | mode
			read(raw)
		}
	}
	// the widest there is, whole and one byte short
	read(append([]byte{0xff}, randomBytes(random, 67)...))
	read(append([]byte{0xff}, randomBytes(random, 66)...))
	for range 80 {
		read(randomBytes(random, 1+random.IntN(12)))
	}
	return written, reads
}

// One key made from 32 bytes of the corpus's own randomness.
type corpusKey struct {
	mini [32]byte
	pair *sr25519.KeyPair
}

func newCorpusKey(mini [32]byte) corpusKey {
	return corpusKey{mini: mini, pair: must(sr25519.NewMiniSecretKeyFromBytes(mini[:])).ExpandEd25519().KeyPair()}
}

func (self corpusKey) public() [32]byte {
	return [32]byte(must(self.pair.PublicKey().MarshalBinary()))
}

type byteReader struct {
	random *rand.Rand
}

func (self byteReader) Read(out []byte) (int, error) {
	return copy(out, randomBytes(self.random, len(out))), nil
}

func (self corpusKey) sign(random *rand.Rand, context string, message []byte) [64]byte {
	transcript := sr25519.NewSigningContext([]byte(context)).NewTranscriptBytes(message)
	signature := must(self.pair.Sign(byteReader{random: random}, transcript))
	return [64]byte(must(signature.MarshalBinary()))
}

func sr25519Verify(public []byte, message []byte, signature []byte) bool {
	key, err := sr25519.NewPublicKeyFromBytes(public)
	if err != nil {
		return false
	}
	parsed, err := sr25519.NewSignatureFromBytes(signature)
	if err != nil {
		return false
	}
	return key.Verify(sr25519.NewSigningContext([]byte("substrate")).NewTranscriptBytes(message), parsed)
}

// The extensions Subtensor adds that GSRPC does not know. The metadata gives each
// an empty encoding, which this checks, so GSRPC has nothing to add for them.
func (self *registry) declareEmptyExtensions() {
	for _, extension := range self.v14.Extrinsic.SignedExtensions {
		name := extensions.SignedExtensionName(extension.Identifier)
		if _, known := extrinsic.PayloadMutatorFns[name]; known {
			continue
		}
		if !self.zeroSize[extension.Type.Int64()] || !self.zeroSize[extension.AdditionalSigned.Int64()] {
			log.Panicf("extension %s is not empty", name)
		}
		extrinsic.PayloadMutatorFns[name] = func(payload *extrinsic.Payload) {}
	}
}

func (self *registry) payload(call types.Call, values extrinsic.SignedFieldValues) *extrinsic.Payload {
	payload := &extrinsic.Payload{EncodedCall: must(codec.Encode(call))}
	for _, extension := range self.v14.Extrinsic.SignedExtensions {
		extrinsic.PayloadMutatorFns[extensions.SignedExtensionName(extension.Identifier)](payload)
	}
	check(payload.MutateSignedFields(values))
	return payload
}

// An era of 64 blocks from the current one, as a runtime encodes it, by hand:
// the trailing zeros of the period less one in the low four bits, the phase above
// them, little endian. GSRPC carries an era's two bytes and does not work them out.
func mortalEra64(current uint64) types.ExtrinsicEra {
	const period, trailingZeros = 64, 6
	encoded := uint16(trailingZeros-1) + uint16(current%period)*16
	return types.ExtrinsicEra{IsMortalEra: true, AsMortalEra: types.MortalEra{First: byte(encoded), Second: byte(encoded >> 8)}}
}

func (self *registry) extrinsics() []extrinsicCase {
	random := self.random
	pick := func(edges []uint64, bits int) uint64 {
		if random.IntN(2) == 0 {
			return edges[random.IntN(len(edges))]
		}
		return max(1, randomUint(random, bits).Uint64())
	}
	out := []extrinsicCase{}
	nonces := []uint32{0, 1, 63, 64, 16383, 16384, 1<<30 - 1, 1 << 30, math.MaxUint32}
	births := []uint64{0, 1, 63, 64, 4095, 1<<32 - 1, 1 << 32, math.MaxUint64}
	for i := range 90 {
		key := newCorpusKey(randomBytes32(random))
		public := key.public()
		one := extrinsicCase{
			Netuid:             uint16(pick([]uint64{1, 25, 255, 256, 65535}, 16)),
			Genesis:            hex.EncodeToString(randomBytes(random, 32)),
			SpecVersion:        uint32(pick([]uint64{1, 486, math.MaxUint32}, 32)),
			TransactionVersion: uint32(pick([]uint64{1, 3, math.MaxUint32}, 32)),
			BirthHash:          hex.EncodeToString(randomBytes(random, 32)),
			BirthBlock:         random.Uint64() >> random.IntN(64),
			Nonce:              random.Uint32() >> random.IntN(32),
			Signer:             hex.EncodeToString(public[:]),
		}
		if i < len(nonces) {
			one.Nonce = nonces[i]
		}
		if i < len(births) {
			one.BirthBlock = births[i]
		}
		hotkey := randomBytes32(random)
		amounts := []uint64{1, 63, 64, 1_000_000_000, 1<<63 - 1, 1 << 63, math.MaxUint64}
		var call types.Call
		switch i % 3 {
		case 0:
			one.Call, one.Hotkey = "SubtensorModule.remove_stake_limit", hex.EncodeToString(hotkey[:])
			one.AmountRao, one.LimitRao = pick(amounts, 64), pick(amounts, 64)
			call = must(types.NewCall(self.meta, one.Call, must(types.NewAccountID(hotkey[:])), types.NewU16(one.Netuid), types.NewU64(one.AmountRao), types.NewU64(one.LimitRao), types.NewBool(false)))
		case 1:
			one.Call, one.Hotkey = "SubtensorModule.register_limit", hex.EncodeToString(hotkey[:])
			one.LimitRao = pick(amounts, 64)
			call = must(types.NewCall(self.meta, one.Call, types.NewU16(one.Netuid), must(types.NewAccountID(hotkey[:])), types.NewU64(one.LimitRao)))
		case 2:
			one.Call, one.CommitmentHash = "Commitments.set_commitment", hex.EncodeToString(hotkey[:])
			call = must(types.NewCall(self.meta, one.Call, types.NewU16(one.Netuid), self.fleetCommitment(hotkey)))
		}
		values := extrinsic.SignedFieldValues{}
		for _, option := range []extrinsic.SigningOption{
			extrinsic.WithEra(mortalEra64(one.BirthBlock), types.NewHash(must(hex.DecodeString(one.BirthHash)))),
			extrinsic.WithNonce(types.NewUCompactFromUInt(uint64(one.Nonce))),
			extrinsic.WithTip(types.NewUCompactFromUInt(0)),
			extrinsic.WithMetadataMode(extensions.CheckMetadataModeDisabled, extensions.CheckMetadataHash{Hash: types.NewEmptyOption[types.H256]()}),
			extrinsic.WithSpecVersion(types.NewU32(one.SpecVersion)),
			extrinsic.WithTransactionVersion(types.NewU32(one.TransactionVersion)),
			extrinsic.WithGenesisHash(types.NewHash(must(hex.DecodeString(one.Genesis)))),
		} {
			option(values)
		}
		payload := self.payload(call, values)
		payloadBytes := must(codec.Encode(payload))
		signed := key.sign(random, "substrate", payloadBytes)
		if 256 < len(payloadBytes) || !must(signature.Verify(payloadBytes, signed[:], "0x"+hex.EncodeToString(key.mini[:]))) {
			log.Panic("GSRPC refuses the signature")
		}
		encode := func(signed [64]byte) []byte {
			return must(codec.Encode(extrinsic.Extrinsic{
				Version: extrinsic.Version4 | extrinsic.BitSigned,
				Signature: &extrinsic.Signature{
					Signer:       must(types.NewMultiAddressFromAccountID(public[:])),
					Signature:    types.MultiSignature{IsSr25519: true, AsSr25519: types.NewSignature(signed[:])},
					SignedFields: payload.SignedFields,
				},
				Method: call,
			}))
		}
		raw := encode(signed)
		hasher := must(hash.NewBlake2b256(nil))
		hasher.Write(raw)
		one.Signature = hex.EncodeToString(signed[:])
		one.CallBytes = hex.EncodeToString(payload.EncodedCall)
		one.Payload = hex.EncodeToString(payloadBytes)
		one.Extrinsic = hex.EncodeToString(raw)
		one.ForFee = hex.EncodeToString(encode([64]byte{}))
		one.Blake2b256 = hex.EncodeToString(hasher.Sum(nil))
		out = append(out, one)
	}
	return out
}

// CommitmentInfo { fields: vec![Data::Raw40(..)] }, with the variant's index as
// the metadata has it.
type commitmentInfo struct {
	Fields []commitmentData
}

type commitmentData struct {
	Variant types.U8
	Raw40   [40]byte
}

func (self *registry) fleetCommitment(commitment [32]byte) commitmentInfo {
	one := commitmentData{}
	copy(one.Raw40[copy(one.Raw40[:], "urfleet1"):], commitment[:])
	for _, entry := range self.v14.Lookup.Types {
		for _, variant := range entry.Type.Def.Variant.Variants {
			if variant.Name == "Raw40" {
				one.Variant = variant.Index
			}
		}
	}
	return commitmentInfo{Fields: []commitmentData{one}}
}

func longPayloads(random *rand.Rand) []longPayloadCase {
	out := []longPayloadCase{}
	for _, length := range []int{0, 1, 255, 256, 257, 258, 512, 1000} {
		key := newCorpusKey(randomBytes32(random))
		public := key.public()
		payload := randomBytes(random, length)
		toSign := payload
		if 256 < length {
			hasher := must(hash.NewBlake2b256(nil))
			hasher.Write(payload)
			toSign = hasher.Sum(nil)
		}
		signed := key.sign(random, "substrate", toSign)
		if !must(signature.Verify(payload, signed[:], "0x"+hex.EncodeToString(key.mini[:]))) {
			log.Panicf("GSRPC refuses the signature of %d bytes", length)
		}
		out = append(out, longPayloadCase{Payload: hex.EncodeToString(payload), Signer: hex.EncodeToString(public[:]), Signature: hex.EncodeToString(signed[:])})
	}
	return out
}

func (self *registry) storageKeys() []storageKeyCase {
	out := []storageKeyCase{}
	add := func(pallet string, item string, args ...[]byte) {
		key := must(types.CreateStorageKey(self.meta, pallet, item, args...))
		one := storageKeyCase{Pallet: pallet, Item: item, Args: []string{}, Key: hex.EncodeToString(key)}
		for _, arg := range args {
			one.Args = append(one.Args, hex.EncodeToString(arg))
		}
		out = append(out, one)
	}
	add("System", "Events")
	add("SubtensorModule", "NominatorMinRequiredStake")
	for i := range 24 {
		account := randomBytes32(self.random)
		switch i {
		case 0:
			account = [32]byte{}
		case 1:
			account = [32]byte(bytes.Repeat([]byte{0xff}, 32))
		}
		netuid := must(codec.Encode(types.NewU16([]uint16{0, 1, 25, 255, 256, 65535}[i%6])))
		add("System", "Account", account[:])
		add("SubtensorModule", "Burn", netuid)
		add("SubtensorModule", "Uids", netuid, account[:])
		add("SubtensorModule", "Owner", account[:])
		add("SubtensorModule", "NetworkRegistrationAllowed", netuid)
		add("Commitments", "CommitmentOf", netuid, account[:])
	}
	return out
}

// StakeInfo as the runtime declares it: two accounts, six compacts and a bool.
type stakeInfo struct {
	Hotkey       types.AccountID
	Coldkey      types.AccountID
	Netuid       types.UCompact
	Stake        types.UCompact
	Locked       types.UCompact
	Emission     types.UCompact
	TaoEmission  types.UCompact
	Drain        types.UCompact
	IsRegistered types.Bool
}

func stakeInfos(random *rand.Rand) []stakeInfoCase {
	out := []stakeInfoCase{}
	for i := range 40 {
		hotkey, coldkey := randomBytes32(random), randomBytes32(random)
		one := stakeInfoCase{
			Hotkey: hex.EncodeToString(hotkey[:]), Coldkey: hex.EncodeToString(coldkey[:]),
			Netuid: uint16(randomUint(random, 16).Uint64()), Present: i != 0, Stake: randomUint(random, 64).Uint64(),
		}
		info := types.NewEmptyOption[stakeInfo]()
		if one.Present {
			compact := func() types.UCompact { return types.NewUCompactFromUInt(randomUint(random, 64).Uint64()) }
			info = types.NewOption(stakeInfo{
				Hotkey: hotkey, Coldkey: coldkey, Netuid: types.NewUCompactFromUInt(uint64(one.Netuid)), Stake: types.NewUCompactFromUInt(one.Stake),
				Locked: compact(), Emission: compact(), TaoEmission: compact(), Drain: compact(), IsRegistered: types.NewBool(random.IntN(2) == 1),
			})
		} else {
			one.Stake = 0
		}
		one.Bytes = hex.EncodeToString(must(codec.Encode(info)))
		out = append(out, one)
	}
	return out
}

// RuntimeDispatchInfo with Subtensor's u64 balance.
type dispatchInfo struct {
	RefTime    types.UCompact
	ProofSize  types.UCompact
	Class      types.U8
	PartialFee types.U64
}

func feeQuotes(random *rand.Rand) []feeQuoteCase {
	out := []feeQuoteCase{}
	for range 40 {
		one := feeQuoteCase{Fee: randomUint(random, 64).Uint64()}
		one.Bytes = hex.EncodeToString(must(codec.Encode(dispatchInfo{
			RefTime: types.NewUCompactFromUInt(randomUint(random, 64).Uint64()), ProofSize: types.NewUCompactFromUInt(randomUint(random, 64).Uint64()),
			Class: types.NewU8(uint8(random.IntN(3))), PartialFee: types.NewU64(one.Fee),
		})))
		out = append(out, one)
	}
	return out
}

func signatures(random *rand.Rand) signatureCorpus {
	out := signatureCorpus{Generator: "internal/subtensor/testdata/gen_parity_corpus.go", Seed: corpusSeed, Context: "substrate"}
	keys := []corpusKey{}
	minis := [][32]byte{{1}, {31: 0x80}, [32]byte(bytes.Repeat([]byte{0xff}, 32))}
	for range 29 {
		minis = append(minis, randomBytes32(random))
	}
	for _, mini := range minis {
		key := newCorpusKey(mini)
		keys = append(keys, key)
		public := key.public()
		secret := must(key.pair.SecretKey().MarshalBinary())
		out.Keys = append(out.Keys, keyCase{MiniSecret: hex.EncodeToString(mini[:]), Secret: hex.EncodeToString(secret[:32]), Public: hex.EncodeToString(public[:])})
	}
	add := func(name string, public [32]byte, message []byte, signed [64]byte, want bool) {
		valid := sr25519Verify(public[:], message, signed[:])
		if valid != want {
			log.Panicf("%s: the verdict is %t", name, valid)
		}
		out.Signatures = append(out.Signatures, signatureCase{Name: name, Public: hex.EncodeToString(public[:]), Message: hex.EncodeToString(message), Signature: hex.EncodeToString(signed[:]), Valid: valid})
	}
	// the group's order, little endian
	order, _ := new(big.Int).SetString("7237005577332262213973186563042994240857116359379907606001950938285454250989", 10)
	for i, key := range keys {
		public := key.public()
		message := randomBytes(random, []int{0, 1, 32, 64, 135, 136, 137, 200, 256, 300}[i%10])
		signed := key.sign(random, "substrate", message)
		add("valid", public, message, signed, true)
		add("another message", public, append(slices.Clone(message), 0), signed, false)
		add("another key", keys[(i+1)%len(keys)].public(), message, signed, false)
		add("another context", public, message, key.sign(random, "other", message), false)
		flip := func(at int, bit int) [64]byte {
			flipped := signed
			flipped[at] ^= 1 << bit
			return flipped
		}
		add("a flipped bit of R", public, message, flip(random.IntN(32), random.IntN(8)), false)
		add("a flipped bit of s", public, message, flip(32+random.IntN(31), random.IntN(8)), false)
		add("no schnorrkel mark", public, message, flip(63, 7), false)
		// s + order is the same scalar: a second encoding of a good signature
		scalar := slices.Clone(signed[32:])
		scalar[31] &= 127
		slices.Reverse(scalar)
		sum := new(big.Int).SetBytes(scalar)
		sum.Add(sum, order)
		raised := sum.FillBytes(make([]byte, 32))
		slices.Reverse(raised)
		malleated := signed
		copy(malleated[32:], raised)
		malleated[63] |= 128
		add("s past the order", public, message, malleated, false)
	}
	key := keys[3]
	public, message := key.public(), []byte("the message")
	signed := key.sign(random, "substrate", message)
	add("R is not a point", public, message, [64]byte(append(bytes.Repeat([]byte{0xff}, 32), signed[32:]...)), false)
	add("R is zero", public, message, [64]byte(append(make([]byte, 32), signed[32:]...)), false)
	add("s is zero", public, message, [64]byte(append(slices.Clone(signed[:32]), append(make([]byte, 31), 0x80)...)), false)
	add("a key that is not a point", [32]byte(bytes.Repeat([]byte{0xff}, 32)), message, signed, false)
	add("a key with a negative field element", [32]byte{1}, message, signed, false)
	// (s*B, s) for the identity key: the equation holds over any message, so this
	// library says yes to a signature nobody's key made
	secret := must(key.pair.SecretKey().MarshalBinary())
	identity := [64]byte(append(slices.Clone(public[:]), secret[:32]...))
	identity[63] |= 128
	add("the identity key", [32]byte{}, message, identity, true)
	return out
}

func metadataBytes(sdkRoot string) []byte {
	encoded := must(os.ReadFile(filepath.Join(sdkRoot, "internal/subtensor/testdata/runtime486-metadata.scale.gz.base64")))
	compressed := must(base64.StdEncoding.DecodeString(string(encoded)))
	return must(io.ReadAll(must(gzip.NewReader(bytes.NewReader(compressed)))))
}

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: gen_parity_corpus.go <sdk repository>")
	}
	sdkRoot := os.Args[1]
	// a fixed seed so that a run writes the same corpus
	random := rand.New(rand.NewPCG(corpusSeed, 0))
	raw := metadataBytes(sdkRoot)
	meta := &types.Metadata{}
	check(codec.Decode(raw, meta))
	self := &registry{meta: meta, v14: &meta.AsMetadataV14, random: random}
	self.measure()
	self.declareEmptyExtensions()

	digest := sha256.Sum256(raw)
	out := corpus{
		Generator: "internal/subtensor/testdata/gen_parity_corpus.go", Seed: corpusSeed,
		MetadataSha256: hex.EncodeToString(digest[:]), Metadata: map[string]string{}, MetadataLines: map[string]int{},
	}
	for section, lines := range self.listing() {
		slices.Sort(lines)
		sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
		out.Metadata[section], out.MetadataLines[section] = hex.EncodeToString(sum[:]), len(lines)
	}
	out.Compacts, out.CompactReads = compacts(random)
	without := []int64{}
	for _, entry := range self.v14.Lookup.Types {
		value, ok := self.randomValue(entry.ID.Int64())
		for range 20 {
			if ok {
				break
			}
			value, ok = self.randomValue(entry.ID.Int64())
		}
		if !ok {
			without = append(without, entry.ID.Int64())
			continue
		}
		out.Values = append(out.Values, value)
	}
	// more of what the sdk reads back: blocks of events and accounts
	for _, storage := range [][2]string{{"System", "Events"}, {"System", "Account"}} {
		entry := must(meta.FindStorageEntryMetadata(storage[0], storage[1])).(types.StorageEntryMetadataV14)
		id := entry.Type.AsPlainType.Int64()
		if entry.IsMap() {
			id = entry.Type.AsMap.Value.Int64()
		}
		for range 30 {
			if value, ok := self.randomValue(id); ok {
				out.Values = append(out.Values, value)
			}
		}
	}
	out.Primitives = self.primitives()
	out.Extrinsics = self.extrinsics()
	out.LongPayloads = longPayloads(random)
	out.StorageKeys = self.storageKeys()
	out.StakeInfos = stakeInfos(random)
	out.FeeQuotes = feeQuotes(random)

	encoded := must(json.Marshal(out))
	compressed := &bytes.Buffer{}
	writer := must(gzip.NewWriterLevel(compressed, gzip.BestCompression))
	must(writer.Write(encoded))
	check(writer.Close())
	check(os.WriteFile(filepath.Join(sdkRoot, "internal/subtensor/testdata/parity-corpus.json.gz.base64"), []byte(base64.StdEncoding.EncodeToString(compressed.Bytes())), 0o644))

	signed := append(must(json.MarshalIndent(signatures(random), "", " ")), '\n')
	check(os.WriteFile(filepath.Join(sdkRoot, "internal/subtensor/testdata/sr25519-parity-corpus.json"), signed, 0o644))
	log.Printf("%d types, %d values, none of types %v, %d bytes of json, %d compressed", len(self.v14.Lookup.Types), len(out.Values), without, len(encoded), compressed.Len())
	log.Printf("metadata lines %v", out.MetadataLines)
	for _, entry := range self.v14.Lookup.Types {
		switch def := entry.Type.Def; {
		case def.IsPrimitive && types.IsI8 <= int(def.Primitive.Si0TypeDefPrimitive):
			log.Printf("type %d is the signed primitive %d", entry.ID.Int64(), def.Primitive.Si0TypeDefPrimitive)
		case def.IsSequence && self.zeroSize[def.Sequence.Type.Int64()]:
			log.Printf("type %d is a sequence of empty values", entry.ID.Int64())
		case def.IsBitSequence:
			log.Printf("type %d is a bit sequence", entry.ID.Int64())
		}
	}
}
