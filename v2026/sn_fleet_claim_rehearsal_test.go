//go:build !ios_extension && !js

package sdk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/urnetwork/sdk/v2026/internal/subtensor"
	"github.com/urnetwork/sdk/v2026/sn/ss58"
)

// TestClaimTestnetRehearsal is the claim's chain half on testnet, for throwaway keys:
// internal/subtensor/TESTNET.md is the checklist. It is skipped unless asked for, and the
// only chain it can write to is testnet. Without BT_CLAIM_TESTNET_ACTION it reads, and
// asks the runtime to validate the signed registration without sending it.
//
// Every action goes through the calls the claim makes (snFleetClaimEngineChain), and sends
// at most one transaction: one with an unknown outcome leaves its hash, and nothing is
// sent again.
func TestClaimTestnetRehearsal(t *testing.T) {
	coldkeyPhrase, hotkeyPhrase := os.Getenv("BT_CLAIM_TESTNET_COLDKEY_PHRASE"), os.Getenv("BT_CLAIM_TESTNET_HOTKEY_PHRASE")
	if coldkeyPhrase == "" || hotkeyPhrase == "" {
		t.Skip("set BT_CLAIM_TESTNET_COLDKEY_PHRASE and BT_CLAIM_TESTNET_HOTKEY_PHRASE to throwaway keys' phrases: internal/subtensor/TESTNET.md")
	}
	netuid := uint16(convertRehearsalEnv(t, "BT_CLAIM_TESTNET_NETUID"))
	if netuid == 0 {
		t.Fatal("BT_CLAIM_TESTNET_NETUID is required")
	}
	action := os.Getenv("BT_CLAIM_TESTNET_ACTION")
	switch action {
	case "", "register", "convert-for-burn", "commit-check", "commit":
	default:
		t.Fatalf("no action %q", action)
	}

	coldkeySigner, err := bittensorSignerFromPhrase(coldkeyPhrase)
	if err != nil {
		t.Fatalf("BT_CLAIM_TESTNET_COLDKEY_PHRASE: %v", err)
	}
	// the claim keeps its hotkey as a seed, which is what a phrase stands for
	miniSecret, err := bittensorLocalKeyMiniSecret(hotkeyPhrase)
	if err != nil {
		t.Fatalf("BT_CLAIM_TESTNET_HOTKEY_PHRASE: %v", err)
	}
	hotkeySeed := miniSecret.Encode()
	hotkeySigner, err := bittensorSignerFromSeed(hotkeySeed)
	if err != nil {
		t.Fatalf("BT_CLAIM_TESTNET_HOTKEY_PHRASE: %v", err)
	}
	coldkey, hotkey := coldkeySigner.PublicKey(), hotkeySigner.PublicKey()
	if coldkey == hotkey {
		t.Fatal("the coldkey and the hotkey are the same key")
	}
	coldkeyAddress, _ := ss58.Encode(coldkey, SnSs58Prefix)
	hotkeyAddress, _ := ss58.Encode(hotkey, SnSs58Prefix)

	// where the coldkey's alpha is staked: the vault's escrow hotkey on mainnet, and
	// here whoever runs this says
	stakeHotkey := hotkey
	if text := os.Getenv("BT_CLAIM_TESTNET_STAKE_HOTKEY"); text != "" {
		stakeHotkey, err = ss58.DecodeWithPrefix(text, SnSs58Prefix)
		if err != nil {
			t.Fatalf("BT_CLAIM_TESTNET_STAKE_HOTKEY: %v", err)
		}
	}

	settings := SnTestnetChainSettings()
	genesis, err := hex.DecodeString(convertRehearsalTestnetGenesis)
	if err != nil {
		t.Fatal(err)
	}
	pins := bittensorChainPins{chainId: SnChainIdTestnet, genesisHash: [32]byte(genesis), escrowHotkey: stakeHotkey, netuid: netuid}
	engine := newBittensorChainEngineWithRpc(&convertRehearsalRpc{client: settings.chainClient(), hotkey: stakeHotkey}, pins)
	sent := 0
	engine.onSend = func(hash string) {
		sent += 1
		fmt.Printf("sending %s\n", hash)
		if 1 < sent {
			t.Error("a second transaction is on its way")
		}
	}
	chain := &snFleetClaimEngineChain{testEngine: engine}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()

	show := func(label string) uint64 {
		t.Helper()
		view, err := engine.signingView(ctx)
		if err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		balance, err := engine.freeBalance(ctx, view, coldkey)
		if err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		hotkeyBalance, err := engine.freeBalance(ctx, view, hotkey)
		if err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		stake, err := engine.chain.Stake(ctx, stakeHotkey, coldkey, netuid)
		if err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		nonce, err := engine.chain.AccountNonce(ctx, coldkey)
		if err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		uid, registered, err := chain.HotkeyUid(ctx, netuid, hotkey)
		if err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		owned, err := chain.HotkeyOwned(ctx, hotkey)
		if err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		commitment, committed, err := chain.FleetCommitment(ctx, netuid, hotkey)
		if err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		fmt.Printf("%s: spec %d head %d subnet %d\n", label, view.version.SpecVersion, view.head.Number, netuid)
		fmt.Printf("  coldkey %s: free %d rao, stake %d rao, nonce %d\n", coldkeyAddress, balance.FreeRao, stake, nonce)
		fmt.Printf("  hotkey %s: free %d rao, registered %v uid %d, owned %v, commitment %v %x\n", hotkeyAddress, hotkeyBalance.FreeRao, registered, uid, owned, committed, commitment)
		return balance.FreeRao
	}
	free := show("before")

	burnPlan := func() *snFleetBurnPlan {
		t.Helper()
		plan, err := chain.BurnPlan(ctx, coldkey)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Printf("plan: burn %d rao, fee %d rao, covered %v, short %d rao, sells everything %v\n", plan.BurnRao, plan.FeeRao, plan.Covered, plan.ShortRao, plan.convertsAll())
		if plan.Convert != nil {
			encoded, _ := json.MarshalIndent(plan.Convert, "", "  ")
			fmt.Println("its sale", string(encoded))
		}
		return plan
	}

	switch action {
	case "":
		plan := burnPlan()
		call, err := subtensor.NewRegisterLimit(netuid, hotkey, max(plan.BurnRao, 1))
		if err != nil {
			t.Fatal(err)
		}
		if err := chain.registerWouldPass(ctx, engine, coldkey, netuid, hotkey, max(plan.BurnRao, 1), call); err != nil {
			fmt.Println("the claim wouldn't sign this:", err)
		}
		signed, err := engine.signCall(ctx, coldkeySigner, call)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Println("the runtime's validation, nothing sent:", convertValidate(ctx, t, engine, signed))
		return
	case "register":
		plan := burnPlan()
		if !plan.Covered {
			t.Fatalf("the coldkey is short of %d rao", plan.ShortRao)
		}
		if err := chain.RegisterLimit(ctx, coldkeyPhrase, netuid, hotkey, plan.BurnRao); err != nil {
			t.Fatalf("register_limit, %d sent: %v", sent, err)
		}
		left := show("after")
		fmt.Printf("it took %d rao; the plan said %d\n", int64(free)-int64(left), plan.BurnRao+plan.FeeRao)
		if _, registered, err := chain.HotkeyUid(ctx, netuid, hotkey); err != nil || !registered {
			t.Fatalf("not registered: %v", err)
		}
		return
	case "convert-for-burn":
		plan := burnPlan()
		if plan.Covered || plan.Convert == nil {
			t.Fatal("there's no sale to make for the burn")
		}
		if err := chain.ConvertForBurn(ctx, coldkeyPhrase, plan); err != nil {
			t.Fatalf("remove_stake_limit, %d sent: %v", sent, err)
		}
		left := show("after")
		fmt.Printf("the coldkey got %d rao; the plan said %d\n", int64(left)-int64(free), plan.Convert.ExpectedNetTaoRao)
		if !burnPlan().Covered {
			t.Error("the sale doesn't pay the burn")
		}
		return
	case "commit-check":
		call, err := subtensor.NewSetFleetCommitment(netuid, sha256.Sum256([]byte("rehearsal")))
		if err != nil {
			t.Fatal(err)
		}
		signed, err := engine.signCall(ctx, hotkeySigner, call)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Println("the runtime's validation, nothing sent:", convertValidate(ctx, t, engine, signed))
		return
	case "commit":
		// another hash each time, so what is read back is this one
		hash := sha256.Sum256([]byte("rehearsal " + time.Now().UTC().Format(time.RFC3339Nano)))
		fmt.Printf("committing %x\n", hash)
		if err := chain.SetFleetCommitment(ctx, hotkeySeed, netuid, hash); err != nil {
			t.Fatalf("set_commitment, %d sent: %v", sent, err)
		}
		show("after")
		if read, found, err := chain.FleetCommitment(ctx, netuid, hotkey); err != nil || !found || read != hash {
			t.Fatalf("read back %x %v %v", read, found, err)
		}
		return
	}
}
