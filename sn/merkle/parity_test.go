package merkle

// Parity with implementations that share no code with this package.
//
// The two corpora are the sn repository's, copied unchanged: go-ethereum's
// keccak256 and ABI encoder and an independent tree builder computed every
// value in them. This module does not link go-ethereum, so the randomized
// tests restate both trees here over a sponge that is first checked against
// crypto/sha3: Keccak-256 is SHA3-256 with another padding byte. The sn
// repository also runs this package against go-ethereum on random inputs
// (sn/merkle/parity_test.go).

import (
	"bytes"
	"crypto/sha3"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math/big"
	"math/bits"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"testing"
)

const (
	ledgerParityCorpusPath = "testdata/ledger_parity_corpus.json"
	merkleParityCorpusPath = "testdata/merkle_parity_corpus.json"

	// Replays a randomized parity test from the seed it logged.
	paritySeedEnv = "SDK_PARITY_SEED"

	parityKeccakPadding = 0x01
	paritySha3Padding   = 0x06
)

// A seeded generator, so a failing run reproduces from the seed it logs.
type parityRandom struct {
	source *rand.ChaCha8
}

func parityRandomForTest(t *testing.T) *parityRandom {
	t.Helper()
	seed := strconv.FormatUint(rand.Uint64(), 10)
	if value := os.Getenv(paritySeedEnv); value != "" {
		seed = value
	}
	t.Logf("replay with %s=%s", paritySeedEnv, seed)
	return &parityRandom{source: rand.NewChaCha8(sha3.Sum256([]byte(t.Name() + "|" + seed)))}
}

func (self *parityRandom) intn(n int) int {
	return int(self.source.Uint64() % uint64(n))
}

func (self *parityRandom) bytes(n int) []byte {
	out := make([]byte, 0, n+8)
	for len(out) < n {
		out = binary.BigEndian.AppendUint64(out, self.source.Uint64())
	}
	return out[:n]
}

func (self *parityRandom) hash() [32]byte {
	return [32]byte(self.bytes(32))
}

// A value below 2^bits, often an extreme or a short one.
func (self *parityRandom) value(bitCount int) *big.Int {
	limit := new(big.Int).Lsh(big.NewInt(1), uint(bitCount))
	switch self.intn(8) {
	case 0:
		return new(big.Int)
	case 1:
		return limit.Sub(limit, big.NewInt(1))
	}
	value := new(big.Int).SetBytes(self.bytes(32))
	return value.Mod(value, limit.Lsh(big.NewInt(1), uint(1+self.intn(bitCount))))
}

// The 256-bit sponge of FIPS 202 at rate 136, written from the standard's step
// mappings, with the given padding byte.
func paritySponge(padding byte, parts ...[]byte) [32]byte {
	const rate = 136
	message := append(bytes.Join(parts, nil), padding)
	message = append(message, make([]byte, (rate-len(message)%rate)%rate)...)
	message[len(message)-1] ^= 0x80
	var lanes [5][5]uint64
	for ; len(message) > 0; message = message[rate:] {
		for i := range rate / 8 {
			lanes[i%5][i/5] ^= binary.LittleEndian.Uint64(message[8*i:])
		}
		// The round constants come from the standard's 8-bit shift register.
		register := byte(1)
		for range 24 {
			var column [5]uint64
			for x := range 5 {
				column[x] = lanes[x][0] ^ lanes[x][1] ^ lanes[x][2] ^ lanes[x][3] ^ lanes[x][4]
			}
			for x := range 5 {
				for y := range 5 {
					lanes[x][y] ^= column[(x+4)%5] ^ bits.RotateLeft64(column[(x+1)%5], 1)
				}
			}
			x, y, moved := 1, 0, lanes[1][0]
			for step := range 24 {
				x, y = y, (2*x+3*y)%5
				moved, lanes[x][y] = lanes[x][y], bits.RotateLeft64(moved, (step+1)*(step+2)/2)
			}
			for y := range 5 {
				row := [5]uint64{lanes[0][y], lanes[1][y], lanes[2][y], lanes[3][y], lanes[4][y]}
				for x := range 5 {
					lanes[x][y] = row[x] ^ ^row[(x+1)%5]&row[(x+2)%5]
				}
			}
			for power := range 7 {
				if register&1 == 1 {
					lanes[0][0] ^= 1 << (1<<power - 1)
				}
				carry := register >> 7
				register = register<<1 ^ carry*0x71
			}
		}
	}
	var out [32]byte
	for i := range 4 {
		binary.LittleEndian.PutUint64(out[8*i:], lanes[i][0])
	}
	return out
}

func parityKeccak(parts ...[]byte) [32]byte {
	return paritySponge(parityKeccakPadding, parts...)
}

func parityWord(value *big.Int) []byte {
	return value.FillBytes(make([]byte, 32))
}

func TestParityKeccak(t *testing.T) {
	random := parityRandomForTest(t)
	for n := range 300 {
		data := random.bytes(n)
		if got, want := paritySponge(paritySha3Padding, data), sha3.Sum256(data); got != want {
			t.Fatalf("the reference sponge gives SHA3-256(%x) = %x, crypto/sha3 %x", data, got, want)
		}
		if got, want := keccak256(data), parityKeccak(data); got != want {
			t.Fatalf("keccak256(%x) = %x, reference %x", data, got, want)
		}
	}
}

// OpenZeppelin's commutative pair hash.
func parityPairHash(a, b [32]byte) [32]byte {
	if bytes.Compare(a[:], b[:]) > 0 {
		a, b = b, a
	}
	return parityKeccak(a[:], b[:])
}

// The root and one audit path over sorted leaves. The left subtree holds the
// largest power of two below the count, as in RFC 6962, which is the shape
// that promoting a trailing node gives.
func parityMerkleTree(sortedLeaves [][32]byte, position int) ([32]byte, [][32]byte) {
	if len(sortedLeaves) == 1 {
		return sortedLeaves[0], [][32]byte{}
	}
	split := 1 << (bits.Len(uint(len(sortedLeaves)-1)) - 1)
	inLeft := position < split
	if !inLeft {
		position -= split
	}
	left, leftPath := parityMerkleTree(sortedLeaves[:split], min(position, split-1))
	right, rightPath := parityMerkleTree(sortedLeaves[split:], min(position, len(sortedLeaves)-split-1))
	if inLeft {
		return parityPairHash(left, right), append(leftPath, right)
	}
	return parityPairHash(left, right), append(rightPath, left)
}

func TestParityMerkleTree(t *testing.T) {
	random := parityRandomForTest(t)
	for n := 1; n <= 40; n++ {
		leaves := make([]Leaf, n)
		sorted := make([][32]byte, n)
		for i := range leaves {
			key, value := random.hash(), random.value(256)
			inner := parityKeccak(key[:], parityWord(value))
			sorted[i] = parityKeccak(inner[:])
			leaves[i] = PayoutLeaf(key, value)
			if leaves[i] != Leaf(sorted[i]) || EffortLeaf(key, value) != leaves[i] {
				t.Fatalf("PayoutLeaf(%x, %s) = %x, reference %x", key, value, leaves[i], sorted[i])
			}
		}
		slices.SortFunc(sorted, func(a, b [32]byte) int { return bytes.Compare(a[:], b[:]) })
		tree := mustTree(t, leaves)
		for i, leaf := range leaves {
			position, _ := slices.BinarySearchFunc(sorted, leaf, func(a [32]byte, b Leaf) int { return bytes.Compare(a[:], b[:]) })
			root, want := parityMerkleTree(sorted, position)
			proof, err := tree.ProofAt(i)
			if err != nil || tree.Root() != root || !slices.Equal(proof, want) {
				t.Fatalf("%d leaves %x: root %x, proof of %d %x, %v; reference %x, %x", n, leaves, tree.Root(), i, proof, err, root, want)
			}
			if !Verify(root, leaf, want) {
				t.Fatalf("%d leaves %x: the reference proof of %d is refused", n, leaves, i)
			}
			changed := slices.Concat(want, [][32]byte{random.hash()})
			if Verify(root, leaf, changed) || len(want) > 0 && Verify(root, leaf, want[1:]) {
				t.Fatalf("%d leaves %x: a changed proof of %d verifies", n, leaves, i)
			}
		}
		if n > 1 {
			leaves[0] = leaves[n-1]
			if _, err := NewTree(leaves); !errors.Is(err, ErrDuplicateLeaf) {
				t.Fatalf("%d leaves with the last one twice: %v", n, err)
			}
		}
	}
}

// Folds random siblings of any width into a root and total, as a claimant
// could state them, so some folds pass 2^256.
func TestParityLedgerClaims(t *testing.T) {
	random := parityRandomForTest(t)
	limit := new(big.Int).Lsh(big.NewInt(1), 256)
	accepted, overflowed := 0, 0
	for i := range 3000 {
		depth := random.intn(30)
		leafCount := uint64(1) << depth
		if depth > 0 {
			leafCount -= random.source.Uint64() % (leafCount / 2)
		}
		index, coldkey, value := random.source.Uint64()%leafCount, random.hash(), random.value(256-i%2*8)
		h, sum, overflow := parityKeccak([]byte{0}, coldkey[:], parityWord(value)), value, false
		proof := []LedgerNode{}
		for level := range depth {
			sibling := LedgerNode{Hash: random.hash(), Sum: random.value(256 - i%2*8)}
			proof = append(proof, sibling)
			if index/(1<<level)%2 == 0 {
				h = parityKeccak([]byte{1}, h[:], parityWord(sum), sibling.Hash[:], parityWord(sibling.Sum))
			} else {
				h = parityKeccak([]byte{1}, sibling.Hash[:], parityWord(sibling.Sum), h[:], parityWord(sum))
			}
			sum = new(big.Int).Add(sum, sibling.Sum)
			if sum.Cmp(limit) >= 0 {
				sum, overflow = sum.Sub(sum, limit), true
			}
		}
		if got := VerifyLedgerProof(h, sum, leafCount, index, coldkey, value, proof); got == overflow {
			t.Fatalf("claim %x %s at %d of %d with proof %+v under %x %s: verify %v, reference overflow %v", coldkey, value, index, leafCount, proof, h, sum, got, overflow)
		}
		if overflow {
			overflowed++
			continue
		}
		accepted++
		coldkeyChanged, rootChanged := coldkey, h
		coldkeyChanged[random.intn(32)] ^= 1 << random.intn(8)
		rootChanged[random.intn(32)] ^= 1 << random.intn(8)
		totalChanged, valueChanged := new(big.Int).Xor(sum, big.NewInt(1)), new(big.Int).Xor(value, big.NewInt(1))
		if VerifyLedgerProof(rootChanged, sum, leafCount, index, coldkey, value, proof) ||
			VerifyLedgerProof(h, totalChanged, leafCount, index, coldkey, value, proof) ||
			VerifyLedgerProof(h, sum, leafCount, index, coldkeyChanged, value, proof) ||
			VerifyLedgerProof(h, sum, leafCount, index, coldkey, valueChanged, proof) ||
			VerifyLedgerProof(h, sum, leafCount, leafCount, coldkey, value, proof) ||
			VerifyLedgerProof(h, sum, leafCount, index, coldkey, value, append(proof, LedgerNode{Sum: new(big.Int)})) {
			t.Fatalf("a changed claim of %x %s at %d of %d with proof %+v under %x %s verifies", coldkey, value, index, leafCount, proof, h, sum)
		}
	}
	if accepted < 100 || overflowed < 100 {
		t.Fatalf("%d accepted and %d overflowing folds do not cover both", accepted, overflowed)
	}
}

func TestParityLedgerCorpus(t *testing.T) {
	raw, err := os.ReadFile(ledgerParityCorpusPath)
	if err != nil {
		t.Fatal(err)
	}
	var file ledgerVectorFile
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	if len(file.Depths) == 0 || len(file.InvalidLeafCounts) == 0 || len(file.LeafHashes) == 0 || len(file.NodeHashes) == 0 || len(file.Trees) == 0 || len(file.ProofCases) == 0 {
		t.Fatalf("%s lacks a section", ledgerParityCorpusPath)
	}
	for _, c := range file.Depths {
		if depth, err := LedgerTreeDepth(c.LeafCount); err != nil || depth != c.Depth {
			t.Fatalf("LedgerTreeDepth(%d) = %d, %v; corpus %d", c.LeafCount, depth, err, c.Depth)
		}
	}
	for _, leafCount := range file.InvalidLeafCounts {
		if _, err := LedgerTreeDepth(leafCount); !errors.Is(err, ErrLedgerLeafCount) {
			t.Fatalf("LedgerTreeDepth(%d): %v", leafCount, err)
		}
	}
	for _, c := range file.LeafHashes {
		if got := hex32(LedgerLeafHash(mustHex32(t, c.Coldkey), vectorUint(t, c.Value))); got != c.Hash {
			t.Fatalf("LedgerLeafHash(%s, %s) = %s, corpus %s", c.Coldkey, c.Value, got, c.Hash)
		}
	}
	for _, c := range file.NodeHashes {
		if got := hex32(LedgerNodeHash(mustHex32(t, c.LeftHash), vectorUint(t, c.LeftSum), mustHex32(t, c.RightHash), vectorUint(t, c.RightSum))); got != c.Hash {
			t.Fatalf("LedgerNodeHash of %+v = %s", c, got)
		}
	}
	for _, tree := range file.Trees {
		for i, account := range tree.Accounts {
			if !VerifyLedgerProof(mustHex32(t, tree.Root), vectorUint(t, tree.Total), tree.LeafCount, vectorIndex(t, account.Index),
				mustHex32(t, account.Coldkey), vectorUint(t, account.Cumulative), vectorProof(t, tree.Proofs[i])) {
				t.Fatalf("%s: account %d does not verify", tree.Name, i)
			}
		}
	}
	for _, c := range file.ProofCases {
		if got := VerifyLedgerProof(mustHex32(t, c.Root), vectorUint(t, c.Total), c.LeafCount, vectorIndex(t, c.Account.Index),
			mustHex32(t, c.Account.Coldkey), vectorUint(t, c.Account.Cumulative), vectorProof(t, c.Proof)); got != c.Valid {
			t.Fatalf("%s: verify = %v, corpus %v %s", c.Name, got, c.Valid, c.Error)
		}
	}
}

func TestParityMerkleCorpus(t *testing.T) {
	raw, err := os.ReadFile(merkleParityCorpusPath)
	if err != nil {
		t.Fatal(err)
	}
	var corpus struct {
		ProofCases []struct {
			Leaf  string   `json:"leaf"`
			Name  string   `json:"name"`
			Proof []string `json:"proof"`
			Root  string   `json:"root"`
			Valid bool     `json:"valid"`
		} `json:"proofCases"`
		TrailLeaves []struct {
			Coverage    string `json:"coverage"`
			FinalDigest string `json:"finalDigest"`
			Hash        string `json:"hash"`
			Index       string `json:"index"`
			PathId      string `json:"pathId"`
			ServerKeyId string `json:"serverKeyId"`
			ServerSigR  string `json:"serverSigR"`
			ServerSigS  string `json:"serverSigS"`
			VpkSigR     string `json:"vpkSigR"`
			VpkSigS     string `json:"vpkSigS"`
		} `json:"trailLeaves"`
		Trees []vectorCase `json:"trees"`
	}
	if err := json.Unmarshal(raw, &corpus); err != nil {
		t.Fatal(err)
	}
	if len(corpus.ProofCases) == 0 || len(corpus.TrailLeaves) == 0 || len(corpus.Trees) == 0 {
		t.Fatalf("%s lacks a section", merkleParityCorpusPath)
	}
	for _, c := range corpus.Trees {
		leaves := []Leaf{}
		for _, leaf := range c.Leaves {
			leaves = append(leaves, PayoutLeaf(mustHex32(t, leaf.Coldkey), mustBig(t, leaf.Value)))
		}
		tree := mustTree(t, leaves)
		if hex32(tree.Root()) != c.Root {
			t.Fatalf("%s: root %s, corpus %s", c.Name, hex32(tree.Root()), c.Root)
		}
		for i := range leaves {
			proof, err := tree.ProofAt(i)
			if err != nil {
				t.Fatal(err)
			}
			if want := parityHashes(t, c.Proofs[i]); !slices.Equal(proof, want) {
				t.Fatalf("%s: proof of %d %x, corpus %x", c.Name, i, proof, want)
			}
		}
	}
	for _, c := range corpus.ProofCases {
		if got := Verify(mustHex32(t, c.Root), Leaf(mustHex32(t, c.Leaf)), parityHashes(t, c.Proof)); got != c.Valid {
			t.Fatalf("%s: verify = %v, corpus %v", c.Name, got, c.Valid)
		}
	}
	for i, c := range corpus.TrailLeaves {
		leaf := TrailLeaf(mustBig(t, c.Index).Uint64(), mustHex32(t, c.PathId), mustBig(t, c.Coverage), mustBig(t, c.ServerKeyId).Uint64(),
			mustHex32(t, c.FinalDigest), mustHex32(t, c.ServerSigR), mustHex32(t, c.ServerSigS), mustHex32(t, c.VpkSigR), mustHex32(t, c.VpkSigS))
		if hex32(leaf) != c.Hash {
			t.Fatalf("trail leaf %d: %s, corpus %s", i, hex32(leaf), c.Hash)
		}
	}
}

func parityHashes(t *testing.T, texts []string) [][32]byte {
	t.Helper()
	hashes := make([][32]byte, len(texts))
	for i, text := range texts {
		hashes[i] = mustHex32(t, text)
	}
	return hashes
}
