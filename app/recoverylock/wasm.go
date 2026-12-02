package recoverylock

import (
	wasmkeeper "github.com/CosmWasm/wasmd/x/wasm/keeper"
	wasmvmtypes "github.com/CosmWasm/wasmvm/v3/types"

	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

// WasmMessenger guards bindings that call keepers directly.
type WasmMessenger struct {
	Next wasmkeeper.Messenger
	Lock *Lock
}

func (m WasmMessenger) DispatchMsg(ctx sdk.Context, contract sdk.AccAddress, port string, msg wasmvmtypes.CosmosMsg) ([]sdk.Event, [][]byte, [][]*codectypes.Any, error) {
	if m.Lock.active(ctx) && m.Lock.Cfg.IsListed(contract) {
		return nil, nil, nil, lockedf("listed accounts require a top-level recovery message")
	}
	return m.Next.DispatchMsg(ctx, contract, port, msg)
}
