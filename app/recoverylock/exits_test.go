package recoverylock

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"

	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	"github.com/stretchr/testify/require"

	errorsmod "cosmossdk.io/errors"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/CosmosContracts/juno/v31/app/recoverylock/core"
)

// fakeWasm maps contract addresses to code ids and code ids to checksums.
type fakeWasm struct {
	contracts map[string]uint64
	codes     map[uint64][]byte
}

func (w fakeWasm) GetContractInfo(_ context.Context, a sdk.AccAddress) *wasmtypes.ContractInfo {
	id, ok := w.contracts[string(a)]
	if !ok {
		return nil
	}
	return &wasmtypes.ContractInfo{CodeID: id}
}

func (w fakeWasm) GetCodeInfo(_ context.Context, id uint64) *wasmtypes.CodeInfo {
	sum, ok := w.codes[id]
	if !ok {
		return nil
	}
	return &wasmtypes.CodeInfo{CodeHash: sum}
}

// TestContractExitRule checks the rule for a listed signer's contract
// execute against every exit message of every kind and the refused variants.
func TestContractExitRule(t *testing.T) {
	listed := bytes.Repeat([]byte{1}, core.AddrLen)
	recovery := bytes.Repeat([]byte{2}, core.AddrLen)
	payer := bytes.Repeat([]byte{3}, core.AddrLen)
	other := bytes.Repeat([]byte{4}, core.AddrLen)
	cfg, err := core.NewConfig([][]byte{listed}, recovery, [][]byte{payer}, 2, 1000)
	require.NoError(t, err)

	// one contract per kind, code id i+1, checksum {i+1, ...}; one contract
	// on an unknown code; one address without a contract
	wasm := fakeWasm{contracts: map[string]uint64{}, codes: map[uint64][]byte{}}
	kinds := make([]string, 0, len(exitKinds))
	for k := range exitKinds {
		kinds = append(kinds, k)
	}
	contractOf := map[string]string{}
	for i, kind := range kinds {
		id := uint64(i + 1)
		sum := bytes.Repeat([]byte{byte(id)}, core.ChecksumLen)
		require.NoError(t, cfg.AddExitCode(sum, kind))
		addr := bytes.Repeat([]byte{byte(0x40 + id)}, 32)
		wasm.contracts[string(addr)] = id
		wasm.codes[id] = sum
		contractOf[kind] = mustString(t, addr)
	}
	unknown := bytes.Repeat([]byte{0x7f}, 32)
	wasm.contracts[string(unknown)] = 99
	wasm.codes[99] = bytes.Repeat([]byte{0x7f}, core.ChecksumLen)
	noContract := mustString(t, bytes.Repeat([]byte{0x7e}, 32))

	l := New(cfg, nil, ac, nil, wasm, nil)
	sender, rec, oth := mustString(t, listed), mustString(t, recovery), mustString(t, other)
	check := func(contract, body string, funds sdk.Coins) error {
		m := &wasmtypes.MsgExecuteContract{Sender: sender, Contract: contract, Msg: []byte(body), Funds: funds}
		// checkMsg wraps rule errors in ErrLocked the same way
		if err := l.Rules.Check(cfg, sdk.Context{}, sdk.MsgTypeURL(m), m, listed); err != nil {
			return errorsmod.Wrap(ErrLocked, err.Error())
		}
		return nil
	}

	allowed := map[string][]string{
		"cw20-stake":                  {`{"unstake":{"amount":"1"}}`, `{"claim":{}}`},
		"cw20-stake-external-rewards": {`{"claim":{}}`},
		"dao-voting-token-staked":     {`{"unstake":{"amount":"1"}}`, `{"claim":{}}`},
		"dao-voting-cw721-staked":     {`{"unstake":{"token_ids":["1","2"]}}`, `{"claim_nfts":{}}`},
	}
	for _, k := range []string{"wyndex-stake", "wynd-stake"} {
		allowed[k] = []string{
			`{"unbond":{"tokens":"1","unbonding_period":2592000}}`, `{"claim":{}}`,
			`{"withdraw_rewards":{}}`, `{"withdraw_rewards":{"owner":null,"receiver":null}}`,
			fmt.Sprintf(`{"withdraw_rewards":{"receiver":%q}}`, sender),
			fmt.Sprintf(`{"withdraw_rewards":{"receiver":%q}}`, rec),
			fmt.Sprintf(`{"withdraw_rewards":{"receiver":%q}}`, strings.ToUpper(rec)),
		}
	}
	require.Len(t, allowed, len(exitKinds))
	for kind, bodies := range allowed {
		for _, body := range bodies {
			t.Run("allowed "+kind+" "+body, func(t *testing.T) {
				require.NoError(t, check(contractOf[kind], body, nil))
			})
		}
		// every message of the kind is covered above
		for name := range exitKinds[kind] {
			found := false
			for _, body := range bodies {
				found = found || strings.HasPrefix(body, `{"`+name+`"`)
			}
			require.True(t, found, "%s %s", kind, name)
		}
	}

	stake, wyndex := contractOf["cw20-stake"], contractOf["wyndex-stake"]
	for _, tc := range []struct {
		name, contract, body string
		funds                sdk.Coins
		want                 string
	}{
		{"funds attached", stake, `{"unstake":{"amount":"1"}}`, sdk.NewCoins(sdk.NewInt64Coin("ujuno", 1)), "with funds"},
		{"unknown code", mustString(t, unknown), `{"unstake":{"amount":"1"}}`, nil, "is not allowed"},
		{"no contract at the address", noContract, `{"claim":{}}`, nil, "is not allowed"},
		{"invalid contract address", "juno1invalid", `{"claim":{}}`, nil, "is not allowed"},
		{"receiver another address", wyndex, fmt.Sprintf(`{"withdraw_rewards":{"receiver":%q}}`, oth), nil, "may only be the wallet or the recovery address"},
		{"receiver the contract", wyndex, fmt.Sprintf(`{"withdraw_rewards":{"receiver":%q}}`, wyndex), nil, "may only be the wallet or the recovery address"},
		{"receiver empty", wyndex, `{"withdraw_rewards":{"receiver":""}}`, nil, "may only be the wallet or the recovery address"},
		{"receiver not a string", wyndex, fmt.Sprintf(`{"withdraw_rewards":{"receiver":[%q]}}`, rec), nil, "must be an address"},
		{"owner set to the wallet", wyndex, fmt.Sprintf(`{"withdraw_rewards":{"owner":%q}}`, sender), nil, "must be absent"},
		{"owner set to another address", wyndex, fmt.Sprintf(`{"withdraw_rewards":{"owner":%q,"receiver":%q}}`, oth, sender), nil, "must be absent"},
		{"stake through receive", stake, `{"receive":{"sender":"x","amount":"1","msg":"e30="}}`, nil, "not an exit message"},
		{"update_config", stake, `{"update_config":{"duration":null}}`, nil, "not an exit message"},
		{"add_hook", stake, fmt.Sprintf(`{"add_hook":{"addr":%q}}`, oth), nil, "not an exit message"},
		{"rebond", wyndex, `{"rebond":{"tokens":"1","bond_from":1,"bond_to":2}}`, nil, "not an exit message"},
		{"delegate_withdrawal", wyndex, fmt.Sprintf(`{"delegate_withdrawal":{"delegated":%q}}`, oth), nil, "not an exit message"},
		{"quick_unbond", wyndex, fmt.Sprintf(`{"quick_unbond":{"stakers":[%q]}}`, sender), nil, "not an exit message"},
		{"exit message of another kind", contractOf["cw20-stake-external-rewards"], `{"unstake":{"amount":"1"}}`, nil, "not an exit message"},
		{"claim_nfts on cw20-stake", stake, `{"claim_nfts":{}}`, nil, "not an exit message"},
		{"extra field", stake, fmt.Sprintf(`{"unstake":{"amount":"1","recipient":%q}}`, oth), nil, "is not allowed"},
		{"extra field on claim", stake, fmt.Sprintf(`{"claim":{"recipient":%q}}`, rec), nil, "is not allowed"},
		{"field in another case", stake, `{"unstake":{"Amount":"1"}}`, nil, "is not allowed"},
		{"key in another case", stake, `{"Unstake":{"amount":"1"}}`, nil, "not an exit message"},
		{"two top-level keys", stake, `{"claim":{},"unstake":{"amount":"1"}}`, nil, "exactly one key"},
		{"duplicate top-level key", stake, `{"claim":{},"claim":{}}`, nil, "duplicate"},
		{"duplicate field", wyndex, fmt.Sprintf(`{"withdraw_rewards":{"receiver":%q,"receiver":%q}}`, sender, oth), nil, "duplicate"},
		{"trailing data", stake, `{"claim":{}} {}`, nil, "trailing"},
		{"body not an object", stake, `{"claim":null}`, nil, "must hold an object"},
		{"message not an object", stake, `["claim"]`, nil, "exactly one key"},
		{"empty message", stake, `{}`, nil, "exactly one key"},
	} {
		t.Run("refused "+tc.name, func(t *testing.T) {
			err := check(tc.contract, tc.body, tc.funds)
			require.ErrorIs(t, err, ErrLocked)
			require.ErrorContains(t, err, tc.want)
		})
	}

	t.Run("token exits stay allowed on any contract", func(t *testing.T) {
		body := fmt.Sprintf(`{"transfer":{"recipient":%q,"amount":"1"}}`, rec)
		for _, c := range []string{stake, noContract, mustString(t, unknown)} {
			require.NoError(t, check(c, body, nil))
		}
	})
	t.Run("migrated contract no longer matches", func(t *testing.T) {
		addr, err := ac.StringToBytes(stake)
		require.NoError(t, err)
		id := wasm.contracts[string(addr)]
		wasm.contracts[string(addr)] = 99
		defer func() { wasm.contracts[string(addr)] = id }()
		err = check(stake, `{"claim":{}}`, nil)
		require.ErrorIs(t, err, ErrLocked)
		require.ErrorContains(t, err, "is not allowed")
	})
	t.Run("no wasm reader", func(t *testing.T) {
		bare := New(cfg, nil, ac, nil, nil, nil)
		m := &wasmtypes.MsgExecuteContract{Sender: sender, Contract: stake, Msg: []byte(`{"claim":{}}`)}
		require.Error(t, bare.Rules.Check(cfg, sdk.Context{}, sdk.MsgTypeURL(m), m, listed))
	})
	t.Run("sender is not the signer", func(t *testing.T) {
		m := &wasmtypes.MsgExecuteContract{Sender: oth, Contract: stake, Msg: []byte(`{"claim":{}}`)}
		require.ErrorContains(t, l.Rules.Check(cfg, sdk.Context{}, sdk.MsgTypeURL(m), m, listed), "is not the signer")
	})
}

// TestDelegatedRewards checks the withdraw_rewards check for any sender.
func TestDelegatedRewards(t *testing.T) {
	listed := bytes.Repeat([]byte{1}, core.AddrLen)
	recovery := bytes.Repeat([]byte{2}, core.AddrLen)
	payer := bytes.Repeat([]byte{3}, core.AddrLen)
	cfg, err := core.NewConfig([][]byte{listed}, recovery, [][]byte{payer}, 2, 1000)
	require.NoError(t, err)
	l := New(cfg, nil, ac, nil, nil, nil)
	owner, rec := mustString(t, listed), mustString(t, recovery)
	delegate := mustString(t, bytes.Repeat([]byte{5}, core.AddrLen))
	for _, tc := range []struct {
		name, body string
		denied     bool
	}{
		{"to the delegate", fmt.Sprintf(`{"withdraw_rewards":{"owner":%q,"receiver":%q}}`, owner, delegate), true},
		{"receiver absent", fmt.Sprintf(`{"withdraw_rewards":{"owner":%q}}`, owner), true},
		{"receiver null", fmt.Sprintf(`{"withdraw_rewards":{"owner":%q,"receiver":null}}`, owner), true},
		{"receiver invalid", fmt.Sprintf(`{"withdraw_rewards":{"owner":%q,"receiver":"x"}}`, owner), true},
		{"owner in upper case", fmt.Sprintf(`{"withdraw_rewards":{"owner":%q,"receiver":%q}}`, strings.ToUpper(owner), delegate), true},
		{"next to another key", fmt.Sprintf(`{"other":{},"withdraw_rewards":{"owner":%q}}`, owner), true},
		{"to the recovery address", fmt.Sprintf(`{"withdraw_rewards":{"owner":%q,"receiver":%q}}`, owner, rec), false},
		{"to the owner", fmt.Sprintf(`{"withdraw_rewards":{"owner":%q,"receiver":%q}}`, owner, owner), false},
		{"unlisted owner", fmt.Sprintf(`{"withdraw_rewards":{"owner":%q,"receiver":%q}}`, delegate, delegate), false},
		{"no owner", `{"withdraw_rewards":{}}`, false},
		{"owner not a string", fmt.Sprintf(`{"withdraw_rewards":{"owner":[%q]}}`, owner), false},
		{"body not an object", `{"withdraw_rewards":"x"}`, false},
		{"other message", fmt.Sprintf(`{"claim":{"owner":%q}}`, owner), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &wasmtypes.MsgExecuteContract{Sender: delegate, Contract: delegate, Msg: []byte(tc.body)}
			err := l.checkSpends(m)
			if tc.denied {
				require.ErrorIs(t, err, ErrLocked)
				require.ErrorContains(t, err, "withdraw_rewards of a listed owner")
			} else {
				require.NoError(t, err)
			}
		})
	}
}

// TestWyndStakeReleaseCode checks the WYND DAO staking code (Juno code id
// 1355, wynddao v1.2.1 wynd_stake.wasm) through the embedded release
// manifest: its checksum is registered as wynd-stake, a listed wallet may
// unbond, claim and withdraw rewards to itself or the recovery address on a
// contract running that code, and every other message or payee is refused.
func TestWyndStakeReleaseCode(t *testing.T) {
	const (
		wyndStake = "9dfbc7104ac69c1ea63ec9767047c567497a21cecda45b2f47d7fbd916a987a1"
		recovery  = "juno1ng0kmvd2rz7mzh9x6227n8mqc43whn587pkxgw"
	)
	cfg, _, err := loadConfig(listedFile, paramsFile, ac, nil, false, ReleaseActivationHeight)
	require.NoError(t, err)
	sum, err := hex.DecodeString(wyndStake)
	require.NoError(t, err)
	kind, ok := cfg.ExitKind(sum)
	require.True(t, ok)
	require.Equal(t, "wynd-stake", kind)

	first, _, _ := strings.Cut(string(listedFile), "\n")
	listed, err := ac.StringToBytes(strings.TrimSpace(first))
	require.NoError(t, err)
	contract := bytes.Repeat([]byte{0x55}, 32)
	wasm := fakeWasm{contracts: map[string]uint64{string(contract): 1355}, codes: map[uint64][]byte{1355: sum}}
	l := New(cfg, nil, ac, nil, wasm, nil)
	sender, addr := mustString(t, listed), mustString(t, contract)
	other := mustString(t, bytes.Repeat([]byte{4}, core.AddrLen))
	check := func(body string) error {
		m := &wasmtypes.MsgExecuteContract{Sender: sender, Contract: addr, Msg: []byte(body)}
		return l.Rules.Check(cfg, sdk.Context{}, sdk.MsgTypeURL(m), m, listed)
	}

	for _, body := range []string{
		`{"unbond":{"tokens":"1000000","unbonding_period":2592000}}`,
		`{"claim":{}}`,
		`{"withdraw_rewards":{}}`,
		fmt.Sprintf(`{"withdraw_rewards":{"receiver":%q}}`, sender),
		fmt.Sprintf(`{"withdraw_rewards":{"receiver":%q}}`, recovery),
	} {
		t.Run("allowed "+body, func(t *testing.T) {
			require.NoError(t, check(body))
		})
	}
	for _, tc := range []struct{ name, body, want string }{
		{"withdraw_rewards to another address", fmt.Sprintf(`{"withdraw_rewards":{"receiver":%q}}`, other), "may only be the wallet or the recovery address"},
		{"withdraw_rewards with an owner", fmt.Sprintf(`{"withdraw_rewards":{"owner":%q}}`, sender), "must be absent"},
		{"rebond", `{"rebond":{"tokens":"1","bond_from":2592000,"bond_to":5184000}}`, "not an exit message"},
		{"delegate_withdrawal", fmt.Sprintf(`{"delegate_withdrawal":{"delegated":%q}}`, other), "not an exit message"},
		{"update_admin", fmt.Sprintf(`{"update_admin":{"admin":%q}}`, other), "not an exit message"},
		{"claim with a recipient", fmt.Sprintf(`{"claim":{"recipient":%q}}`, other), "is not allowed"},
	} {
		t.Run("refused "+tc.name, func(t *testing.T) {
			require.ErrorContains(t, check(tc.body), tc.want)
		})
	}
}

func mustString(t *testing.T, b []byte) string {
	t.Helper()
	s, err := ac.BytesToString(b)
	require.NoError(t, err)
	return s
}

// innerWasm counts the contract executes that reach it.
type innerWasm struct {
	wasmtypes.MsgServer
	executes int
}

func (s *innerWasm) ExecuteContract(context.Context, *wasmtypes.MsgExecuteContract) (*wasmtypes.MsgExecuteContractResponse, error) {
	s.executes++
	return &wasmtypes.MsgExecuteContractResponse{}, nil
}

// TestWasmMsgServerChecksCurrentCode checks that WasmMsgServer applies the
// contract exit rule of a listed sender to the code the contract runs when
// the execute runs, so a migration earlier in the transaction is seen.
func TestWasmMsgServerChecksCurrentCode(t *testing.T) {
	listed := bytes.Repeat([]byte{1}, core.AddrLen)
	recovery := bytes.Repeat([]byte{2}, core.AddrLen)
	payer := bytes.Repeat([]byte{3}, core.AddrLen)
	contract := bytes.Repeat([]byte{4}, 32)
	cfg, err := core.NewConfig([][]byte{listed}, recovery, [][]byte{payer}, 2, 1000)
	require.NoError(t, err)
	allowed := bytes.Repeat([]byte{1}, core.ChecksumLen)
	require.NoError(t, cfg.AddExitCode(allowed, "cw20-stake"))
	wasm := fakeWasm{
		contracts: map[string]uint64{string(contract): 1},
		codes:     map[uint64][]byte{1: allowed, 2: bytes.Repeat([]byte{2}, core.ChecksumLen)},
	}
	inner := &innerWasm{}
	server := WasmMsgServer{MsgServer: inner, L: New(cfg, nil, ac, nil, wasm, nil)}
	ctx := sdk.Context{}.WithContext(context.Background()).WithBlockHeight(2)
	claim := &wasmtypes.MsgExecuteContract{Sender: mustString(t, listed), Contract: mustString(t, contract), Msg: []byte(`{"claim":{}}`)}

	_, err = server.ExecuteContract(ctx, claim)
	require.NoError(t, err)
	require.Equal(t, 1, inner.executes)

	// the contract now runs a code whose checksum is not in exit_codes
	wasm.contracts[string(contract)] = 2
	res, err := server.ExecuteContract(ctx, claim)
	require.ErrorIs(t, err, ErrLocked)
	require.ErrorContains(t, err, `"claim" is not allowed`)
	require.Nil(t, res)
	require.Equal(t, 1, inner.executes)
}
