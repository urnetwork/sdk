//go:build ignore

/**
 * Generate the vectors that hold this package's own crypto to Go's.
 *
 * src/lag carries an Ed25519 verifier (tweetnacl_verify.ts, feed.ts) and an
 * AES-CTR counter layout (keystream.ts) of its own. crypto/ed25519,
 * crypto/sha512, crypto/aes and filippo.io/edwards25519 give the answers in
 * test/crypto_parity_vectors.json, which test/crypto_parity.test.ts replays:
 *
 *   ed25519     public key, message, signature
 *               -> whether ed25519.Verify takes it, and whether the signature
 *                  equation holds with S reduced (what TweetNaCl, which does not
 *                  check S < L, must answer)
 *   ed25519long as ed25519, with the message repeated to a length
 *   sha512      length n -> the hash of the bytes 0, 1, 2, ... mod 251
 *   reduce      64 bytes -> them modulo the group order
 *   point       32 bytes -> the encoding of the negated point, whether the
 *               point is of small order, and whether the 32 bytes are its
 *               canonical encoding; or "refused"
 *   keystream   key, stream, offset, length -> the AES-128-CTR bytes
 *   keystream256  the same -> their sha256
 *   uploadkey   base64url text -> the 16 key bytes, or "refused"
 *
 * Bytes are hex, except an uploadkey's text. The vectors others published are
 * in test/ed25519_published_vectors.json; this generator refuses to run if Go
 * disagrees with one of them.
 *
 * The output never changes: the bytes come from SHAKE256 of a fixed label.
 * `-check` compares it with the committed file without writing it.
 */

package main

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/sha3"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"math/big"
	"os"
	"slices"
	"strconv"

	"filippo.io/edwards25519"
)

const (
	vectorsPath   = "test/crypto_parity_vectors.json"
	publishedPath = "test/ed25519_published_vectors.json"
)

type vector struct {
	Kind string   `json:"kind"`
	In   []string `json:"in"`
	Out  []string `json:"out"`
	Note string   `json:"note,omitempty"`
}

// The order of the group, and the field's prime.
var (
	groupOrder, _ = new(big.Int).SetString("7237005577332262213973186563042994240857116359379907606001950938285454250989", 10)
	fieldPrime    = new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 255), big.NewInt(19))
)

func main() {
	check := flag.Bool("check", false, "compare against committed output without writing it")
	flag.Parse()
	output, err := generate()
	if err == nil {
		if *check {
			current, readErr := os.ReadFile(vectorsPath)
			if readErr != nil || !bytes.Equal(current, output) {
				err = fmt.Errorf("%s is stale; run `make generate_crypto_parity` and commit the result", vectorsPath)
			}
		} else {
			err = os.WriteFile(vectorsPath, output, 0644)
		}
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error generating crypto parity vectors: %v\n", err)
		os.Exit(1)
	}
	if *check {
		fmt.Println("Generated crypto parity vectors are up to date")
	} else {
		fmt.Println("Generated crypto parity vectors successfully")
	}
}

func generate() ([]byte, error) {
	if err := checkPublished(); err != nil {
		return nil, err
	}
	source := sha3.NewSHAKE256()
	source.Write([]byte("urnetwork sdk js crypto parity v1"))
	next := func(n int) []byte {
		out := make([]byte, n)
		source.Read(out)
		return out
	}
	vectors := slices.Concat(
		ed25519Vectors(next),
		sha512Vectors(),
		reduceVectors(next),
		pointVectors(next),
		keystreamVectors(next),
		uploadKeyVectors(next),
	)
	// one vector a line, so that a change reads as one
	var out bytes.Buffer
	out.WriteString("[\n")
	for i, v := range vectors {
		line, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		out.Write(line)
		if i < len(vectors)-1 {
			out.WriteByte(',')
		}
		out.WriteByte('\n')
	}
	out.WriteString("]\n")
	return out.Bytes(), nil
}

// The published verdicts are ed25519.Verify's.
func checkPublished() error {
	data, err := os.ReadFile(publishedPath)
	if err != nil {
		return err
	}
	vectors := []vector{}
	if err := json.Unmarshal(data, &vectors); err != nil {
		return err
	}
	for _, v := range vectors {
		fields := [3][]byte{}
		for i := range fields {
			if fields[i], err = hex.DecodeString(v.In[i]); err != nil {
				return err
			}
		}
		if valid := ed25519.Verify(fields[0], fields[1], fields[2]); valid != (v.Out[0] == "valid") {
			return fmt.Errorf("crypto/ed25519 answers %t for the published %s vector %s", valid, v.Kind, v.Note)
		}
	}
	return nil
}

func verdict(ok bool, yes string, no string) string {
	if ok {
		return yes
	}
	return no
}

// The least significant byte first, as Ed25519 writes a number.
func littleEndian(n *big.Int, size int) []byte {
	out := n.FillBytes(make([]byte, size))
	slices.Reverse(out)
	return out
}

// Whether R is the encoding of [S]B - [h]A with S reduced modulo the group
// order: the check of crypto_sign_open, which leaves the range of S open.
func equationHolds(publicKey []byte, message []byte, signature []byte) bool {
	a, err := new(edwards25519.Point).SetBytes(publicKey)
	if err != nil {
		return false
	}
	h := sha512.Sum512(slices.Concat(signature[:32], publicKey, message))
	k, err := new(edwards25519.Scalar).SetUniformBytes(h[:])
	if err != nil {
		return false
	}
	s, err := new(edwards25519.Scalar).SetUniformBytes(append(slices.Clone(signature[32:]), make([]byte, 32)...))
	if err != nil {
		return false
	}
	r := new(edwards25519.Point).VarTimeDoubleScalarBaseMult(k, new(edwards25519.Point).Negate(a), s)
	return bytes.Equal(r.Bytes(), signature[:32])
}

func ed25519Vectors(next func(int) []byte) []vector {
	vectors := []vector{}
	add := func(note string, publicKey []byte, message []byte, signature []byte) {
		vectors = append(vectors, vector{
			Kind: "ed25519",
			In:   []string{hex.EncodeToString(publicKey), hex.EncodeToString(message), hex.EncodeToString(signature)},
			Out: []string{
				verdict(ed25519.Verify(publicKey, message, signature), "valid", "invalid"),
				verdict(equationHolds(publicKey, message, signature), "holds", "fails"),
			},
			Note: note,
		})
	}
	flip := func(data []byte, bit int) []byte {
		out := slices.Clone(data)
		out[bit/8] ^= 1 << (bit % 8)
		return out
	}

	// signatures, and each with one bit of one part changed. 64 bytes are
	// hashed before the message, so these lengths cross two SHA-512 blocks.
	for i := range 40 {
		key := ed25519.NewKeyFromSeed(next(32))
		publicKey := []byte(key.Public().(ed25519.PublicKey))
		message := next(1 + i*5)
		signature := ed25519.Sign(key, message)
		bits := binary.LittleEndian.Uint32(next(4))
		add("signed", publicKey, message, signature)
		switch i % 4 {
		case 0:
			add("changed message", publicKey, flip(message, int(bits)%(8*len(message))), signature)
		case 1:
			add("changed R", publicKey, message, flip(signature, int(bits%256)))
		case 2:
			add("changed S", publicKey, message, flip(signature, 256+int(bits%252)))
		case 3:
			add("changed key", flip(publicKey, int(bits%256)), message, signature)
		}
	}

	// S past the group order: the same equation, which Go refuses
	key := ed25519.NewKeyFromSeed(next(32))
	publicKey := []byte(key.Public().(ed25519.PublicKey))
	message := next(40)
	signature := ed25519.Sign(key, message)
	reversed := slices.Clone(signature[32:])
	slices.Reverse(reversed)
	s := new(big.Int).SetBytes(reversed)
	for times := range int64(16) {
		shifted := new(big.Int).Add(s, new(big.Int).Mul(groupOrder, big.NewInt(times)))
		if shifted.BitLen() <= 256 {
			add(fmt.Sprintf("S + %dL", times), publicKey, message, slices.Concat(signature[:32], littleEndian(shifted, 32)))
		}
	}
	for _, edge := range []struct {
		note string
		s    *big.Int
	}{
		{"S = 0", big.NewInt(0)},
		{"S = 1", big.NewInt(1)},
		{"S = L - 1", new(big.Int).Sub(groupOrder, big.NewInt(1))},
		{"S = L", groupOrder},
		{"S = L + 1", new(big.Int).Add(groupOrder, big.NewInt(1))},
		{"S = 2^252", new(big.Int).Lsh(big.NewInt(1), 252)},
		{"S = 2^256 - 1", new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1))},
	} {
		add(edge.note, publicKey, message, slices.Concat(signature[:32], littleEndian(edge.s, 32)))
		// with R = [S]B and A the neutral element, the equation holds for this S
		scalar, _ := new(edwards25519.Scalar).SetUniformBytes(littleEndian(edge.s, 64))
		r := new(edwards25519.Point).ScalarBaseMult(scalar).Bytes()
		add(edge.note+", R = [S]B, neutral A", littleEndian(big.NewInt(1), 32), message, slices.Concat(r, littleEndian(edge.s, 32)))
	}

	// small order keys in every encoding of them, each against the R that the
	// equation gives, when S is zero, and against a few of the others
	for i, a := range smallOrderEncodings() {
		for j, r := range smallOrderEncodings() {
			candidate := slices.Concat(r, make([]byte, 32))
			if equationHolds(a, []byte("small order"), candidate) || (i+j)%7 == 0 {
				add("small order A and R", a, []byte("small order"), candidate)
			}
		}
	}

	// keys and R with a small order part: the equation has no cofactor, so it
	// holds for one residue of h in eight
	for i := range 32 {
		torsion, _ := new(edwards25519.Point).SetBytes(smallOrderEncodings()[i%8])
		secret, _ := new(edwards25519.Scalar).SetUniformBytes(next(64))
		nonce, _ := new(edwards25519.Scalar).SetUniformBytes(next(64))
		a := new(edwards25519.Point).ScalarBaseMult(secret)
		a.Add(a, torsion)
		r := new(edwards25519.Point).ScalarBaseMult(nonce)
		if i%2 == 1 {
			r.Add(r, torsion)
		}
		mixedMessage := next(8)
		h := sha512.Sum512(slices.Concat(r.Bytes(), a.Bytes(), mixedMessage))
		k, _ := new(edwards25519.Scalar).SetUniformBytes(h[:])
		mixedS := new(edwards25519.Scalar).MultiplyAdd(k, secret, nonce)
		add("mixed order", a.Bytes(), mixedMessage, slices.Concat(r.Bytes(), mixedS.Bytes()))
	}

	// a record as large as a feed frame
	for _, length := range []int{1000, 4096, 65536} {
		unit := next(64)
		long := bytes.Repeat(unit, length/64+1)[:length]
		longSignature := ed25519.Sign(key, long)
		for _, candidate := range [][]byte{longSignature, flip(longSignature, 300)} {
			vectors = append(vectors, vector{
				Kind: "ed25519long",
				In:   []string{hex.EncodeToString(publicKey), hex.EncodeToString(unit), strconv.Itoa(length), hex.EncodeToString(candidate)},
				Out: []string{
					verdict(ed25519.Verify(publicKey, long, candidate), "valid", "invalid"),
					verdict(equationHolds(publicKey, long, candidate), "holds", "fails"),
				},
			})
		}
	}
	return vectors
}

// The eight points of small order, then the other encodings of them that a
// decoder which does not check its input takes: y + p, and the sign bit on x = 0.
func smallOrderEncodings() [][]byte {
	// a point of order eight (RFC 7748's list gives its u; this is its Edwards y)
	generator, err := hex.DecodeString("c7176a703d4dd84fba3c0b760d10670f2a2053fa2c39ccc64ec7fd7792ac037a")
	if err != nil {
		panic(err)
	}
	torsion, err := new(edwards25519.Point).SetBytes(generator)
	if err != nil {
		panic(err)
	}
	encodings := [][]byte{}
	point := edwards25519.NewIdentityPoint()
	for range 8 {
		encodings = append(encodings, point.Bytes())
		point.Add(point, torsion)
	}
	if point.Equal(edwards25519.NewIdentityPoint()) != 1 {
		panic("the generator's order is not eight")
	}
	one := big.NewInt(1)
	sign := new(big.Int).Lsh(one, 255)
	minusOne := new(big.Int).Sub(fieldPrime, one)
	for _, y := range []*big.Int{
		new(big.Int).Add(sign, one),
		new(big.Int).Add(sign, minusOne),
		fieldPrime,
		new(big.Int).Add(sign, fieldPrime),
		new(big.Int).Add(fieldPrime, one),
		new(big.Int).Add(sign, new(big.Int).Add(fieldPrime, one)),
	} {
		encodings = append(encodings, littleEndian(y, 32))
	}
	return encodings
}

func sha512Vectors() []vector {
	vectors := []vector{}
	lengths := []int{1000, 1024, 65536}
	for length := range 260 {
		lengths = append(lengths, length)
	}
	slices.Sort(lengths)
	for _, length := range lengths {
		message := make([]byte, length)
		for i := range message {
			message[i] = byte(i % 251)
		}
		sum := sha512.Sum512(message)
		vectors = append(vectors, vector{Kind: "sha512", In: []string{strconv.Itoa(length)}, Out: []string{hex.EncodeToString(sum[:])}})
	}
	return vectors
}

func reduceVectors(next func(int) []byte) []vector {
	vectors := []vector{}
	add := func(wide []byte) {
		scalar, err := new(edwards25519.Scalar).SetUniformBytes(wide)
		if err != nil {
			panic(err)
		}
		vectors = append(vectors, vector{Kind: "reduce", In: []string{hex.EncodeToString(wide)}, Out: []string{hex.EncodeToString(scalar.Bytes())}})
	}
	for range 64 {
		add(next(64))
	}
	one := big.NewInt(1)
	top := new(big.Int).Sub(new(big.Int).Lsh(one, 512), one)
	largestMultiple := new(big.Int).Mul(groupOrder, new(big.Int).Div(top, groupOrder))
	for _, n := range []*big.Int{
		big.NewInt(0), one, groupOrder, new(big.Int).Lsh(groupOrder, 1), new(big.Int).Lsh(groupOrder, 200),
		new(big.Int).Lsh(one, 252), new(big.Int).Lsh(one, 255), new(big.Int).Lsh(one, 256), new(big.Int).Lsh(one, 511),
		largestMultiple, top,
	} {
		for _, delta := range []int64{-1, 0, 1} {
			if edge := new(big.Int).Add(n, big.NewInt(delta)); 0 <= edge.Sign() && edge.BitLen() <= 512 {
				add(littleEndian(edge, 64))
			}
		}
	}
	return vectors
}

func pointVectors(next func(int) []byte) []vector {
	vectors := []vector{}
	add := func(encoding []byte) {
		out := []string{"refused"}
		if point, err := new(edwards25519.Point).SetBytes(encoding); err == nil {
			smallOrder := new(edwards25519.Point).MultByCofactor(point).Equal(edwards25519.NewIdentityPoint()) == 1
			out = []string{
				hex.EncodeToString(new(edwards25519.Point).Negate(point).Bytes()),
				verdict(smallOrder, "small order", "not small order"),
				verdict(bytes.Equal(point.Bytes(), encoding), "canonical", "non-canonical"),
			}
		}
		vectors = append(vectors, vector{Kind: "point", In: []string{hex.EncodeToString(encoding)}, Out: out})
	}
	// about half of all strings are points
	for range 128 {
		add(next(32))
	}
	for _, encoding := range smallOrderEncodings() {
		add(encoding)
	}
	sign := new(big.Int).Lsh(big.NewInt(1), 255)
	for delta := range int64(24) {
		// the smallest y, and those on both sides of the prime: past it, 2^255 - 1
		// is the last that fits
		for _, y := range []*big.Int{big.NewInt(delta), new(big.Int).Add(fieldPrime, big.NewInt(delta-5))} {
			if y.BitLen() <= 255 {
				add(littleEndian(y, 32))
				add(littleEndian(new(big.Int).Add(sign, y), 32))
			}
		}
	}
	return vectors
}

func keystreamVectors(next func(int) []byte) []vector {
	vectors := []vector{}
	keystream := func(key []byte, stream uint64, offset uint64, length int) []byte {
		block, err := aes.NewCipher(key)
		if err != nil {
			panic(err)
		}
		counter := make([]byte, 16)
		binary.BigEndian.PutUint64(counter[:8], stream)
		binary.BigEndian.PutUint64(counter[8:], offset/16)
		out := make([]byte, length)
		cipher.NewCTR(block, counter).XORKeyStream(out, out)
		return out
	}
	in := func(key []byte, stream uint64, offset uint64, length int) []string {
		return []string{hex.EncodeToString(key), strconv.FormatUint(stream, 10), strconv.FormatUint(offset, 10), strconv.Itoa(length)}
	}
	add := func(note string, key []byte, stream uint64, offset uint64, length int) {
		vectors = append(vectors, vector{Kind: "keystream", In: in(key, stream, offset, length),
			Out: []string{hex.EncodeToString(keystream(key, stream, offset, length))}, Note: note})
	}

	// published: the first block of stream 0 is AES of the zero block, which
	// NIST's AESAVS lists for these keys (VarKey128) and the GCM specification
	// for the zero key, with AES of the block counters 1 and 2
	for _, published := range []struct {
		note   string
		key    string
		offset uint64
		out    string
	}{
		{"AESAVS VarKey128 0", "80000000000000000000000000000000", 0, "0edd33d3c621e546455bd8ba1418bec8"},
		{"AESAVS VarKey128 127", "ffffffffffffffffffffffffffffffff", 0, "a1f6258c877d5fcd8964484538bfc92c"},
		{"GCM test case 1, H", "00000000000000000000000000000000", 0, "66e94bd4ef8a2c3b884cfa59ca342b2e"},
		{"GCM test case 1, E(K, Y0)", "00000000000000000000000000000000", 16, "58e2fccefa7e3061367f1d57a4e7455a"},
		{"GCM test case 2, C", "00000000000000000000000000000000", 32, "0388dace60b6a392f328c2b971b2fe78"},
	} {
		key, err := hex.DecodeString(published.key)
		if err != nil {
			panic(err)
		}
		if got := hex.EncodeToString(keystream(key, 0, published.offset, 16)); got != published.out {
			panic(fmt.Sprintf("crypto/aes gives %s for %s", got, published.note))
		}
		add(published.note, key, 0, published.offset, 16)
	}

	// each end of what a JavaScript number holds exactly, and a counter that
	// carries into its next byte
	streams := []uint64{0, 1, 3, 255, 256, 1<<31 - 1, 1 << 31, 1<<32 - 1, 1 << 32, 1<<53 - 1}
	offsets := []uint64{0, 16, 255 * 16, 65535 * 16, 1<<32 - 16, 1 << 32, 1<<35 - 16, 1 << 35, 1<<36 - 16, 1 << 36, 1<<53 - 16}
	for _, stream := range streams {
		for _, offset := range offsets {
			add("", next(16), stream, offset, 48)
		}
	}
	for length := range 65 {
		random := binary.LittleEndian.Uint64(next(8))
		add("", next(16), random>>11, binary.LittleEndian.Uint64(next(8))>>11/16*16, length)
	}
	for _, length := range []int{65536, 1<<20 + 4096 + 5} {
		key := next(16)
		sum := sha256.Sum256(keystream(key, 2, 0, length))
		vectors = append(vectors, vector{Kind: "keystream256", In: in(key, 2, 0, length), Out: []string{hex.EncodeToString(sum[:])}})
	}
	return vectors
}

// An upload key is 16 bytes of base64url, with the padding or without.
func uploadKeyVectors(next func(int) []byte) []vector {
	vectors := []vector{}
	add := func(text string) {
		key, err := base64.RawURLEncoding.DecodeString(text)
		if err != nil {
			key, err = base64.URLEncoding.DecodeString(text)
		}
		out := "refused"
		if err == nil && len(key) == 16 {
			out = hex.EncodeToString(key)
		}
		vectors = append(vectors, vector{Kind: "uploadkey", In: []string{text}, Out: []string{out}})
	}
	for length := range 34 {
		add(base64.RawURLEncoding.EncodeToString(next(length)))
		add(base64.URLEncoding.EncodeToString(next(length)))
	}
	for range 16 {
		add(base64.RawURLEncoding.EncodeToString(next(16)))
	}
	key := bytes.Repeat([]byte{0xfb, 0xef, 0xff}, 6)[:16]
	text := base64.RawURLEncoding.EncodeToString(key)
	add(text)
	add(base64.RawStdEncoding.EncodeToString(key))
	// the four bits after the last byte are not checked
	add(text[:21] + "_")
	for _, character := range []string{" ", "+", "/", "=", ".", "!", "\x00", "é"} {
		add(text[:10] + character + text[11:])
	}
	return vectors
}
