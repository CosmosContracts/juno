package recoverylock

import (
	"fmt"

	"cosmossdk.io/core/address"
	errorsmod "cosmossdk.io/errors"

	"github.com/cosmos/cosmos-sdk/codec"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	"github.com/cosmos/cosmos-sdk/x/authz"

	"github.com/CosmosContracts/juno/v31/app/recoverylock/core"
)

// ErrLocked is returned for everything the lock rejects by rule. Messages
// whose signers or wrapped messages cannot be decoded are refused with
// ErrInvalidRequest.
var ErrLocked = errorsmod.Register("recoverylock", 1, "recovery lock")

// Lock bundles configuration, rules and the codecs it needs.
type Lock struct {
	Cfg   *core.Config
	Rules *core.Registry
	cdc   codec.Codec
	addr  address.Codec
	// wasm reads contract and code info for the contract exit rule.
	wasm WasmReader
	// lastHeight returns the latest committed height (baseapp
	// LastBlockHeight). Used only in CheckTx when the context height is 0,
	// which happens right after a node restart.
	lastHeight func() int64
	// querier answers the cw721 owner_of query (SetContractQuerier).
	querier ContractQuerier
}

// New builds a lock with the standard rules registered (bank send and
// multi-send to the recovery address, undelegate, withdraw delegator reward,
// withdraw validator commission, set withdraw address, contract exits).
// Chains add their own exit rules on top.
func New(cfg *core.Config, cdc codec.Codec, accAddr address.Codec, distr DistrReader, wasm WasmReader, lastHeight func() int64) *Lock {
	l := &Lock{Cfg: cfg, Rules: core.NewRegistry(), cdc: cdc, addr: accAddr, wasm: wasm, lastHeight: lastHeight}
	registerStandardRules(l, distr)
	return l
}

// AddrBytes decodes a bech32 account address with the chain's codec.
func (l *Lock) AddrBytes(s string) ([]byte, error) { return l.addr.StringToBytes(s) }

// AddrString encodes account address bytes with the chain's codec.
func (l *Lock) AddrString(b []byte) (string, error) { return l.addr.BytesToString(b) }

// active is the single entry check used by every component. In block
// execution it uses the block height and block time. In CheckTx the context
// carries the last committed height (0 right after a restart, then the
// committed height is used), so the next block is that height + 1; if the
// block time is unknown, expiry is ignored. Both only make the mempool
// stricter, never consensus.
func (l *Lock) active(ctx sdk.Context) bool {
	if l == nil || l.Cfg == nil {
		return false
	}
	if !ctx.IsCheckTx() {
		return l.Cfg.Active(ctx.BlockHeight(), ctx.BlockTime().Unix())
	}
	h := ctx.BlockHeight()
	if h == 0 && l.lastHeight != nil {
		h = l.lastHeight()
	}
	h++
	if ctx.BlockTime().IsZero() {
		return l.Cfg.HeightActive(h)
	}
	return l.Cfg.Active(h, ctx.BlockTime().Unix())
}

// checkMsg applies the rules to msg and, recursively, to the messages wrapped
// in an authz MsgExec (ante traversal). A listed signer of a wrapped message
// is refused. A wrapped message whose signers cannot be decoded is skipped
// here and its own wrapped messages are still checked: SDK authz refuses it
// at execution before dispatch, so the transaction fails in the same phase
// as without the lock.
// It returns whether any listed signer was involved.
func (l *Lock) checkMsg(ctx sdk.Context, msg sdk.Msg, nested bool) (bool, error) {
	signers, _, err := l.cdc.GetMsgV1Signers(msg)
	if err != nil {
		if !nested {
			return false, errorsmod.Wrap(sdkerrors.ErrInvalidRequest, err.Error())
		}
		signers = nil
	}
	involved := false
	for _, s := range signers {
		if !l.Cfg.IsListed(s) {
			continue
		}
		involved = true
		if nested {
			return true, lockedf("listed accounts require a top-level recovery message")
		}
		if err := l.checkRule(ctx, msg, s); err != nil {
			return true, err
		}
	}
	// The stateless contract checks run here; the cw721 approval check,
	// which reads contract state, runs in ContractDecorator after fee
	// deduction and signature verification.
	if err := l.checkSpends(msg); err != nil {
		return involved, err
	}
	if exec, ok := msg.(*authz.MsgExec); ok {
		inner, err := exec.GetMessages()
		if err != nil {
			return involved, errorsmod.Wrap(sdkerrors.ErrInvalidRequest, err.Error())
		}
		for _, m := range inner {
			sub, err := l.checkMsg(ctx, m, true)
			involved = involved || sub
			if err != nil {
				return involved, err
			}
		}
	}
	return involved, nil
}

// checkRule applies the rule registered for the type of msg to the listed
// signer.
func (l *Lock) checkRule(ctx sdk.Context, msg sdk.Msg, signer []byte) error {
	if err := l.Rules.Check(l.Cfg, ctx, sdk.MsgTypeURL(msg), msg, signer); err != nil {
		return errorsmod.Wrap(ErrLocked, err.Error())
	}
	return nil
}

// checkDispatch refuses a message with a listed signer in internal dispatch.
// The messages wrapped in an authz MsgExec are checked when authz dispatches
// each of them through the same router.
func (l *Lock) checkDispatch(ctx sdk.Context, msg sdk.Msg) error {
	signers, _, err := l.cdc.GetMsgV1Signers(msg)
	if err != nil {
		return errorsmod.Wrap(sdkerrors.ErrInvalidRequest, err.Error())
	}
	for _, s := range signers {
		if l.Cfg.IsListed(s) {
			return lockedf("listed accounts require a top-level recovery message")
		}
	}
	return l.checkContractSpend(ctx, msg)
}

func lockedf(format string, a ...any) error {
	return errorsmod.Wrap(ErrLocked, fmt.Sprintf(format, a...))
}
