package recoverylock

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	wasmkeeper "github.com/CosmWasm/wasmd/x/wasm/keeper"
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/CosmosContracts/juno/v31/app/recoverylock/core"
)

// WasmReader is the part of the wasm keeper the contract exit rule needs.
type WasmReader interface {
	GetContractInfo(ctx context.Context, contractAddress sdk.AccAddress) *wasmtypes.ContractInfo
	GetCodeInfo(ctx context.Context, codeID uint64) *wasmtypes.CodeInfo
}

// LazyWasm reads the wasm keeper, which is constructed after the lock.
type LazyWasm struct {
	Keeper *wasmkeeper.Keeper
}

func (w *LazyWasm) GetContractInfo(ctx context.Context, contractAddress sdk.AccAddress) *wasmtypes.ContractInfo {
	return w.Keeper.GetContractInfo(ctx, contractAddress)
}

func (w *LazyWasm) GetCodeInfo(ctx context.Context, codeID uint64) *wasmtypes.CodeInfo {
	return w.Keeper.GetCodeInfo(ctx, codeID)
}

// exitField says what an exit message field may hold.
type exitField int

const (
	exitAny    exitField = iota // any value, checked by the contract
	exitAbsent                  // absent or null
	exitPayee                   // absent, null, the signer or the recovery address
)

// exitKinds lists, per contract kind, the exit and claim messages a listed
// wallet may send to a contract whose code checksum is in exit_codes, and
// the fields each message may carry. Every listed message pays the sender
// (the listed wallet) in the source matched to each checksum, or the
// address in a field marked exitPayee. Other fields and other messages are
// refused.
//
//	cw20-stake (DAO DAO v1.0.0, v2.1.0): unstake, claim
//	cw20-stake-external-rewards (DAO DAO v1.0.0): claim
//	dao-voting-token-staked (DAO DAO v2.4.0, v2.7.0): unstake, claim
//	dao-voting-cw721-staked (DAO DAO v2.1.0, v2.4.0): unstake, claim_nfts
//	wyndex-stake (WYNDex v2.0.0): unbond, claim, withdraw_rewards
//	wynd-stake (WYND DAO v1.2.1): unbond, claim, withdraw_rewards
//
// withdraw_rewards pays the receiver field, or the sender when it is absent;
// its owner field withdraws another owner's rewards and must be absent.
var exitKinds = map[string]map[string]map[string]exitField{
	"cw20-stake": {
		"unstake": {"amount": exitAny},
		"claim":   {},
	},
	"cw20-stake-external-rewards": {
		"claim": {},
	},
	"dao-voting-token-staked": {
		"unstake": {"amount": exitAny},
		"claim":   {},
	},
	"dao-voting-cw721-staked": {
		"unstake":    {"token_ids": exitAny},
		"claim_nfts": {},
	},
	"wyndex-stake": {
		"unbond":           {"tokens": exitAny, "unbonding_period": exitAny},
		"claim":            {},
		"withdraw_rewards": {"owner": exitAbsent, "receiver": exitPayee},
	},
	"wynd-stake": {
		"unbond":           {"tokens": exitAny, "unbonding_period": exitAny},
		"claim":            {},
		"withdraw_rewards": {"owner": exitAbsent, "receiver": exitPayee},
	},
}

// contractKind returns the kind registered in exit_codes for the code the
// contract runs now. A contract migrated to another code no longer matches.
func (l *Lock) contractKind(ctx sdk.Context, c *core.Config, contract string) (string, bool) {
	if l.wasm == nil {
		return "", false
	}
	addr, err := l.AddrBytes(contract)
	if err != nil {
		return "", false
	}
	info := l.wasm.GetContractInfo(ctx, addr)
	if info == nil {
		return "", false
	}
	code := l.wasm.GetCodeInfo(ctx, info.CodeID)
	if code == nil {
		return "", false
	}
	return c.ExitKind(code.CodeHash)
}

// checkPositionExit checks a contract execute message of a listed signer
// against the exit messages of the contract kind. The JSON is parsed
// strictly (duplicate keys at any level and trailing data are refused); the
// message must have exactly one top-level key holding an object.
func (l *Lock) checkPositionExit(c *core.Config, kind string, msg, signer []byte) error {
	msgs := exitKinds[kind]
	v, err := core.StrictJSON(msg)
	if err != nil {
		return lockedf("contract message: %v", err)
	}
	top, ok := v.(map[string]any)
	if !ok || len(top) != 1 {
		return lockedf("contract message must be an object with exactly one key")
	}
	for _, key := range slices.Sorted(maps.Keys(top)) {
		x := top[key]
		fields, ok := msgs[key]
		if !ok {
			return lockedf("contract message %q is not an exit message of a %s contract (only %s)", key, kind, exitNames(msgs))
		}
		body, ok := x.(map[string]any)
		if !ok {
			return lockedf("contract message %q must hold an object", key)
		}
		for _, name := range slices.Sorted(maps.Keys(body)) {
			val := body[name]
			kindOf, ok := fields[name]
			if !ok {
				return lockedf("contract message %q field %s is not allowed", key, name)
			}
			switch kindOf {
			case exitAny:
			case exitAbsent:
				if val != nil {
					return lockedf("contract message %q field %s must be absent", key, name)
				}
			case exitPayee:
				if val == nil {
					continue
				}
				s, ok := val.(string)
				if !ok {
					return lockedf("contract message %q field %s must be an address", key, name)
				}
				addr, err := l.AddrBytes(s)
				if err != nil || (!bytes.Equal(addr, signer) && !c.IsRecovery(addr)) {
					return lockedf("contract message %q field %s may only be the wallet or the recovery address", key, name)
				}
			default:
				return lockedf("contract message %q field %s has no check", key, name)
			}
		}
	}
	return nil
}

func exitNames(msgs map[string]map[string]exitField) string {
	return strings.Join(slices.Sorted(maps.Keys(msgs)), ", ")
}

// checkDelegatedRewards refuses a withdraw_rewards, by any sender, whose
// owner is a listed address, unless the receiver is the recovery address or
// the owner. WYNDex and WYND staking let an owner delegate the withdrawal of
// its rewards (delegate_withdrawal); the delegate then withdraws them to any
// receiver, or to itself when the receiver is absent. A delegation set before
// activation stays in contract storage, so the delegate, not the listed
// wallet, signs these messages. Like checkCW20Allowance, the match is loose
// (top-level key and "owner" only).
func (l *Lock) checkDelegatedRewards(msg sdk.Msg) error {
	execute, ok := msg.(*wasmtypes.MsgExecuteContract)
	if !ok {
		return nil
	}
	var top map[string]json.RawMessage
	if json.Unmarshal(execute.Msg, &top) != nil {
		return nil
	}
	raw, ok := top["withdraw_rewards"]
	if !ok {
		return nil
	}
	var body map[string]json.RawMessage
	if json.Unmarshal(raw, &body) != nil {
		return nil
	}
	owner, ok := l.addressField(body, "owner")
	if !ok || !l.Cfg.IsListed(owner) {
		return nil
	}
	if receiver, ok := l.addressField(body, "receiver"); ok && (l.Cfg.IsRecovery(receiver) || bytes.Equal(receiver, owner)) {
		return nil
	}
	return lockedf("withdraw_rewards of a listed owner may only pay the owner or the recovery address")
}

// checkSpends runs the checks that apply to contract executes by any sender:
// cw20 allowance spends and delegated reward withdrawals of listed owners.
func (l *Lock) checkSpends(msg sdk.Msg) error {
	if err := l.checkCW20Allowance(msg); err != nil {
		return err
	}
	return l.checkDelegatedRewards(msg)
}
