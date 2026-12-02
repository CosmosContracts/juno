package recoverylock

import (
	"context"

	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	"google.golang.org/grpc"

	gogogrpc "github.com/cosmos/gogoproto/grpc"

	errorsmod "cosmossdk.io/errors"

	"github.com/cosmos/cosmos-sdk/baseapp"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	txtypes "github.com/cosmos/cosmos-sdk/types/tx"
	"github.com/cosmos/cosmos-sdk/x/auth/ante"
	"github.com/cosmos/cosmos-sdk/x/authz"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
)

// SendRestriction permits bank debits from listed accounts only when the
// destination is the recovery address.
func (l *Lock) SendRestriction() banktypes.SendRestrictionFn {
	return func(ctx context.Context, from, to sdk.AccAddress, _ sdk.Coins) (sdk.AccAddress, error) {
		sctx := sdk.UnwrapSDKContext(ctx)
		if !l.active(sctx) || !l.Cfg.IsListed(from) || l.Cfg.IsRecovery(to) {
			return to, nil
		}
		return nil, lockedf("coins of %s may only go to the recovery address", from)
	}
}

// StakingBank guards liquid coins entering bonded or unbonding pools through
// the staking debit API.
type StakingBank struct {
	stakingtypes.BankKeeper
	L *Lock
}

// DelegateCoinsFromAccountToModule rejects listed delegators while active.
func (b StakingBank) DelegateCoinsFromAccountToModule(ctx context.Context, sender sdk.AccAddress, module string, amt sdk.Coins) error {
	if l := b.L; l.active(sdk.UnwrapSDKContext(ctx)) && l.Cfg.IsListed(sender) {
		return lockedf("%s may not delegate", sender)
	}
	return b.BankKeeper.DelegateCoinsFromAccountToModule(ctx, sender, module, amt)
}

// Router rejects listed signers in internal SDK messages, including nested
// authz messages. Top-level transaction messages use the BaseApp router and
// pass through Decorator, which validates the fee payer, and top-level
// contract executes are checked again by WasmMsgServer.
type Router struct {
	Inner baseapp.MessageRouter
	L     *Lock
}

// Handler returns the inner handler wrapped with the lock check.
func (r Router) Handler(msg sdk.Msg) baseapp.MsgServiceHandler { return r.wrap(r.Inner.Handler(msg)) }

// HandlerByTypeURL returns the inner handler wrapped with the lock check.
func (r Router) HandlerByTypeURL(typeURL string) baseapp.MsgServiceHandler {
	return r.wrap(r.Inner.HandlerByTypeURL(typeURL))
}

func (r Router) wrap(h baseapp.MsgServiceHandler) baseapp.MsgServiceHandler {
	if h == nil {
		return nil
	}
	return func(ctx sdk.Context, msg sdk.Msg) (*sdk.Result, error) {
		if r.L.active(ctx) {
			if err := r.L.checkDispatch(ctx, msg); err != nil {
				return nil, err
			}
			ctx = ctx.WithValue(dispatchCheckedKey{}, msg)
		}
		return h(ctx, msg)
	}
}

// dispatchCheckedKey marks, in the context Router passes to the handler, the
// message that checkDispatch has just checked.
type dispatchCheckedKey struct{}

// wasmMsgService is the name of the wasm Msg service that MsgServices wraps.
const wasmMsgService = "cosmwasm.wasm.v1.Msg"

// MsgServices registers the Msg services of the modules on Inner, the
// BaseApp router, and wraps the wasm Msg service with WasmMsgServer.
type MsgServices struct {
	Inner gogogrpc.Server
	L     *Lock
}

// RegisterService registers ss on Inner, wrapped if it is the wasm Msg
// service.
func (r MsgServices) RegisterService(sd *grpc.ServiceDesc, ss any) {
	if s, ok := ss.(wasmtypes.MsgServer); ok && sd.ServiceName == wasmMsgService {
		ss = WasmMsgServer{MsgServer: s, L: r.L}
	}
	r.Inner.RegisterService(sd, ss)
}

// WasmMsgServer checks a contract execute again right before it runs, while
// the lock is active: the rule of a listed sender (checkRule, whose contract
// exit rule reads the code checksum the contract runs now) and the cw721
// approval check (checkCW721Approval). The ante handler checks every message
// of a transaction before the first one runs, so an earlier message of the
// same transaction can migrate the contract a later execute calls or change
// the owner of the token it moves. An execute that Router has just checked
// is not checked again; Router refuses listed signers.
type WasmMsgServer struct {
	wasmtypes.MsgServer
	L *Lock
}

// ExecuteContract checks msg and runs it.
func (s WasmMsgServer) ExecuteContract(goCtx context.Context, msg *wasmtypes.MsgExecuteContract) (*wasmtypes.MsgExecuteContractResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)
	if s.L.active(ctx) {
		if checked, _ := ctx.Value(dispatchCheckedKey{}).(*wasmtypes.MsgExecuteContract); checked != msg {
			if sender, err := s.L.AddrBytes(msg.Sender); err == nil && s.L.Cfg.IsListed(sender) {
				if err := s.L.checkRule(ctx, msg, sender); err != nil {
					return nil, err
				}
			}
			if err := s.L.checkCW721Approval(ctx, msg); err != nil {
				return nil, err
			}
		}
	}
	return s.MsgServer.ExecuteContract(goCtx, msg)
}

// Decorator checks the recovery policy before fee deduction, sponsorship,
// bypass checks and payout. BaseApp discards the ante cache on error. The
// cw721 approval check, which reads contract state, runs later in
// ContractDecorator.
type Decorator struct{ L *Lock }

// AnteHandle rejects a transaction that involves a listed address (as signer
// of a message at any depth or as fee payer) unless every message with a
// listed signer is allowed and the fee is paid by the configured fee payer
// set, without a fee granter, and is not zero. A listed fee granter of an
// otherwise unlisted transaction is refused by FeeGrants when the fee
// handler uses the allowance.
func (d Decorator) AnteHandle(ctx sdk.Context, tx sdk.Tx, simulate bool, next sdk.AnteHandler) (sdk.Context, error) {
	l := d.L
	if !l.active(ctx) {
		return next(ctx, tx, simulate)
	}
	msgs := tx.GetMsgs()
	if len(msgs) == 0 {
		// Nothing to check, and FeePayer() would panic on an empty signer
		// list. baseapp refuses transactions without messages before the
		// ante handler runs.
		return next(ctx, tx, simulate)
	}
	involved := false
	for _, m := range msgs {
		sub, err := l.checkMsg(ctx, m, false)
		if err != nil {
			return ctx, err
		}
		involved = involved || sub
	}
	feeTx, ok := tx.(sdk.FeeTx)
	if !ok {
		if involved {
			return ctx, lockedf("transaction without fee information")
		}
		return next(ctx, tx, simulate)
	}
	payer := feeTx.FeePayer()
	if l.Cfg.IsListed(payer) {
		involved = true
	}
	if involved {
		var explicitPayer, granter string
		if protoTx, ok := tx.(interface{ GetProtoTx() *txtypes.Tx }); ok {
			// Read the granter without calling FeeGranter, which panics on
			// an invalid address.
			fee := protoTx.GetProtoTx().GetAuthInfo().GetFee()
			explicitPayer = fee.GetPayer()
			granter = fee.GetGranter()
		}
		if explicitPayer == "" || !l.Cfg.IsFeePayer(payer) {
			return ctx, lockedf("fee must be paid by one of the configured fee payers")
		}
		if granter != "" {
			return ctx, lockedf("fee grants are not allowed")
		}
		fee := feeTx.GetFee()
		if len(fee) != 1 || fee[0].Denom != "ujuno" || !fee[0].IsPositive() {
			return ctx, lockedf("fee must be positive in ujuno")
		}
	}
	return next(ctx, tx, simulate)
}

// ContractDecorator runs the cw721 approval check (checkCW721Approval) on
// every message of the transaction and on the messages wrapped in authz
// MsgExec at any depth. The check reads contract state with an owner_of
// query, so the ante handler places this decorator after fee deduction and
// signature verification: a transaction with an invalid signature or a fee
// its payer cannot pay is refused before any query runs. The stateless
// checks stay in Decorator, before fee deduction.
type ContractDecorator struct{ L *Lock }

// AnteHandle refuses a transaction whose contract executes move or burn a
// cw721 token of a listed owner through an approval, while the lock is
// active.
func (d ContractDecorator) AnteHandle(ctx sdk.Context, tx sdk.Tx, simulate bool, next sdk.AnteHandler) (sdk.Context, error) {
	if d.L.active(ctx) {
		for _, m := range tx.GetMsgs() {
			if err := d.L.checkContractState(ctx, m); err != nil {
				return ctx, err
			}
		}
	}
	return next(ctx, tx, simulate)
}

// checkContractState applies checkCW721Approval to msg and, recursively, to
// the messages wrapped in an authz MsgExec. Decorator has already decoded
// every wrapped message and refused the ones that do not decode.
func (l *Lock) checkContractState(ctx sdk.Context, msg sdk.Msg) error {
	if err := l.checkCW721Approval(ctx, msg); err != nil {
		return err
	}
	exec, ok := msg.(*authz.MsgExec)
	if !ok {
		return nil
	}
	inner, err := exec.GetMessages()
	if err != nil {
		return errorsmod.Wrap(sdkerrors.ErrInvalidRequest, err.Error())
	}
	for _, m := range inner {
		if err := l.checkContractState(ctx, m); err != nil {
			return err
		}
	}
	return nil
}

// FeeGrants refuses fee allowances granted by listed accounts while the lock
// is active. The fee handlers call UseGrantedFees only on the routes that
// spend an allowance, so a granter field that a route leaves unused does not
// change the transaction.
type FeeGrants struct {
	ante.FeegrantKeeper
	L *Lock
}

// UseGrantedFees rejects a listed granter while active.
func (g FeeGrants) UseGrantedFees(ctx context.Context, granter, grantee sdk.AccAddress, fee sdk.Coins, msgs []sdk.Msg) error {
	if l := g.L; l.active(sdk.UnwrapSDKContext(ctx)) && l.Cfg.IsListed(granter) {
		return lockedf("fee grants of listed accounts are not allowed")
	}
	return g.FeegrantKeeper.UseGrantedFees(ctx, granter, grantee, fee, msgs)
}
