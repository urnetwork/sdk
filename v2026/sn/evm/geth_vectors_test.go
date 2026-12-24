package evm

// Replays go-ethereum's answers (testdata/geth_vectors.json) through this
// package. The sdk does not depend on go-ethereum, so the vectors are made,
// and the comparison repeated over random cases, in the sn repository:
// miner/onchain/sdk_evm_parity_test.go.

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/urnetwork/sdk/v2026/sn/merkle"
)

// One case: a kind, its inputs and what go-ethereum gives for them. Numbers
// are decimal, bytes are hex.
type gethVector struct {
	Kind string   `json:"kind"`
	In   []string `json:"in"`
	Out  []string `json:"out"`
}

// This package's answer to one case, in the form the vector holds.
func replayGethVector(vector gethVector) (out []string, err error) {
	number := func(text string) *big.Int {
		value, ok := new(big.Int).SetString(text, 10)
		if !ok {
			err = errors.Join(err, fmt.Errorf("%q is not a number", text))
			return new(big.Int)
		}
		return value
	}
	small := func(text string) uint64 {
		value := number(text)
		if !value.IsUint64() {
			err = errors.Join(err, fmt.Errorf("%q is not a uint64", text))
		}
		return value.Uint64()
	}
	data := func(text string) []byte {
		value, dataErr := hex.DecodeString(text)
		err = errors.Join(err, dataErr)
		return value
	}
	word := func(text string) (value [32]byte) {
		if copy(value[:], data(text)) != len(value) {
			err = errors.Join(err, fmt.Errorf("%q is not 32 bytes", text))
		}
		return value
	}
	address := func(text string) (value [20]byte) {
		if copy(value[:], data(text)) != len(value) {
			err = errors.Join(err, fmt.Errorf("%q is not 20 bytes", text))
		}
		return value
	}
	words := func(text string) (values [][32]byte) {
		for _, item := range strings.FieldsFunc(text, func(r rune) bool { return r == ',' }) {
			values = append(values, word(item))
		}
		return values
	}
	nodes := func(text string) (values []merkle.LedgerNode) {
		for _, item := range strings.FieldsFunc(text, func(r rune) bool { return r == ',' }) {
			hash, sum, _ := strings.Cut(item, ":")
			values = append(values, merkle.LedgerNode{Hash: word(hash), Sum: number(sum)})
		}
		return values
	}
	give := func(value []byte, giveErr error) []string {
		err = errors.Join(err, giveErr)
		return []string{hex.EncodeToString(value)}
	}
	signed := func(hash [32]byte, raw []byte, txHash [32]byte, signErr error) []string {
		err = errors.Join(err, signErr)
		return []string{hex.EncodeToString(hash[:]), hex.EncodeToString(raw), hex.EncodeToString(txHash[:])}
	}

	in := vector.In
	switch vector.Kind {
	case "address":
		key, keyErr := PrivateKeyFromBytes(data(in[0]))
		if keyErr != nil {
			return nil, keyErr
		}
		out = []string{AddressHex(AddressOf(key))}
	case "legacy":
		key, keyErr := PrivateKeyFromBytes(data(in[0]))
		if keyErr != nil {
			return nil, keyErr
		}
		chainId := number(in[1])
		tx := &LegacyTx{Nonce: small(in[2]), GasPrice: number(in[3]), Gas: small(in[4]), To: address(in[5]), Value: number(in[6]), Data: data(in[7])}
		raw, txHash, signErr := tx.Signed(chainId, key)
		out = signed(tx.SigningHash(chainId), raw, txHash, signErr)
	case "dynamic":
		key, keyErr := PrivateKeyFromBytes(data(in[0]))
		if keyErr != nil {
			return nil, keyErr
		}
		chainId := number(in[1])
		tx := &DynamicFeeTx{Nonce: small(in[2]), MaxPriorityFeePerGas: number(in[3]), MaxFeePerGas: number(in[4]), Gas: small(in[5]), To: address(in[6]), Value: number(in[7]), Data: data(in[8])}
		raw, txHash, signErr := tx.Signed(chainId, key)
		out = signed(tx.SigningHash(chainId), raw, txHash, signErr)
	case "recover":
		signer, recoverErr := Recover(word(in[0]), &Signature{R: number(in[1]), S: number(in[2]), RecId: byte(small(in[3]))})
		if recoverErr != nil {
			return []string{"refused"}, err
		}
		out = []string{hex.EncodeToString(signer[:])}
	case "claim":
		out = give(PackClaim(number(in[0]), number(in[1]), word(in[2]), number(in[3]), words(in[4])))
	case "entitlement":
		out = give(PackEntitlement(number(in[0]), number(in[1])))
	case "rootCommitments":
		out = give(PackRootCommitments(number(in[0]), number(in[1])))
	case "leafClaimed":
		out = give(PackLeafClaimed(number(in[0]), word(in[1])))
	case "currentEpoch":
		out = give(PackCurrentEpoch(), nil)
	case "epochStartBlock":
		out = give(PackEpochStartBlock(number(in[0])))
	case "policyAt":
		out = give(PackPolicyAt(number(in[0])))
	case "claimKey":
		key, keyErr := ClaimKey(number(in[0]), word(in[1]))
		out = give(key[:], keyErr)
	case "payoutLeaf":
		leaf, leafErr := PayoutLeaf(word(in[0]), number(in[1]))
		out = give(leaf[:], leafErr)
	case "ledgerClaim":
		out = give(PackLedgerClaim(small(in[0]), small(in[1]), small(in[2]), word(in[3]), number(in[4]), nodes(in[5])))
	case "ledgerRoots":
		out = give(PackLedgerRoots(small(in[0]), small(in[1])), nil)
	case "ledgerClaimed":
		out = give(PackLedgerClaimed(small(in[0]), small(in[1])), nil)
	case "escrowHotkey":
		out = give(PackEscrowHotkey(), nil)
	case "vault2Pools":
		out = give(PackVault2Pools(small(in[0])), nil)
	case "transferStake":
		out = give(PackTransferStake(word(in[0]), word(in[1]), small(in[2]), small(in[3])), nil)
	case "claimMany":
		claims := []*LedgerClaim{}
		for _, item := range in[2:] {
			fields := strings.Split(item, "/")
			claims = append(claims, &LedgerClaim{NoId: small(fields[0]), RootIndex: small(fields[1]), Index: small(fields[2]), Coldkey: word(fields[3]), Cumulative: number(fields[4]), Proof: nodes(fields[5])})
		}
		out = give(PackClaimMany(address(in[0]), claims, small(in[1])))
	default:
		return nil, fmt.Errorf("unknown kind %q", vector.Kind)
	}
	return out, err
}

func TestGethVectors(t *testing.T) {
	raw, err := os.ReadFile("testdata/geth_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	vectors := []gethVector{}
	if err := json.Unmarshal(raw, &vectors); err != nil {
		t.Fatal(err)
	}
	kindCounts := map[string]int{}
	refused := 0
	for _, vector := range vectors {
		kindCounts[vector.Kind] += 1
		got, err := replayGethVector(vector)
		if err != nil || !reflect.DeepEqual(got, vector.Out) {
			t.Errorf("%s(%s):\n  got         %s, %v\n  go-ethereum %s", vector.Kind, strings.Join(vector.In, ", "), got, err, vector.Out)
		}
		if vector.Out[0] == "refused" {
			refused += 1
		}
	}
	if len(kindCounts) != 20 || refused == 0 {
		t.Fatalf("%d kinds and %d refusals in the vectors: %v", len(kindCounts), refused, kindCounts)
	}
}

// What the Ethereum wiki's RLP examples and the length boundaries encode to,
// and the length of a list whose body passes 64 KiB.
func TestRlpLengthForms(t *testing.T) {
	for _, c := range []struct {
		got  []byte
		want string
	}{
		{rlpBytes([]byte("dog")), "83646f67"},
		{rlpList(rlpBytes([]byte("cat")), rlpBytes([]byte("dog"))), "c88363617483646f67"},
		{rlpBytes(nil), "80"},
		{rlpList(), "c0"},
		{rlpBytes([]byte{0}), "00"},
		{rlpBytes([]byte{0x0f}), "0f"},
		{rlpBytes([]byte{0x7f}), "7f"},
		{rlpBytes([]byte{0x80}), "8180"},
		{rlpUint64(0), "80"},
		{rlpUint64(1024), "820400"},
		{rlpList(rlpList(), rlpList(rlpList()), rlpList(rlpList(), rlpList(rlpList()))), "c7c0c1c0c3c0c1c0"},
		{rlpLength(55, 0x80), "b7"},
		{rlpLength(56, 0x80), "b838"},
		{rlpLength(255, 0xc0), "f8ff"},
		{rlpLength(256, 0xc0), "f90100"},
		{rlpLength(65535, 0xc0), "f9ffff"},
		{rlpLength(65536, 0x80), "ba010000"},
		{rlpLength(16777216, 0xc0), "fb01000000"},
	} {
		if !bytes.Equal(c.got, mustHexBytes(t, c.want)) {
			t.Errorf("got %x, want %s", c.got, c.want)
		}
	}
}
