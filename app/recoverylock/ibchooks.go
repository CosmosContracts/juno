package recoverylock

import (
	"encoding/json"

	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"

	ibchooks "github.com/cosmos/ibc-apps/modules/ibc-hooks/v10"
	ibchookstypes "github.com/cosmos/ibc-apps/modules/ibc-hooks/v10/types"
	transfertypes "github.com/cosmos/ibc-go/v10/modules/apps/transfer/types"
	channeltypes "github.com/cosmos/ibc-go/v10/modules/core/04-channel/types"
	ibcexported "github.com/cosmos/ibc-go/v10/modules/core/exported"

	sdk "github.com/cosmos/cosmos-sdk/types"
)

// IBCHooks guards the contract call that ibc-hooks makes for an ICS-20
// packet with a "wasm" memo. ibc-hooks executes it through the wasm message
// server, not through the guarded router, so the checks of contract
// executes by any sender (checkContractSpend) run here. Every other hook is
// the embedded one.
type IBCHooks struct {
	*ibchooks.WasmHooks
	L *Lock
}

// OnRecvPacketOverride refuses, with the error acknowledgement ibc-hooks
// returns for a failed contract call, a packet whose contract call spends a
// cw20 allowance, withdraws delegated rewards or uses a cw721 approval of a
// listed owner (see checkContractSpend). The sender ibc-hooks derives for
// the packet is never listed, so the cw721 owner check always applies.
func (h IBCHooks) OnRecvPacketOverride(im ibchooks.IBCMiddleware, ctx sdk.Context, channelVersion string, packet channeltypes.Packet, relayer sdk.AccAddress) ibcexported.Acknowledgement {
	if h.L.active(ctx) && h.ProperlyConfigured() {
		var data transfertypes.FungibleTokenPacketData
		if json.Unmarshal(packet.GetData(), &data) == nil {
			routed, contract, msg, err := ibchooks.ValidateAndParseMemo(data.GetMemo(), data.Receiver)
			if routed && err == nil && contract != nil && msg != nil {
				execute := &wasmtypes.MsgExecuteContract{Contract: contract.String(), Msg: msg}
				if err := h.L.checkContractSpend(ctx, execute); err != nil {
					return ibchooks.NewEmitErrorAcknowledgement(ctx, ibchookstypes.ErrWasmError, err.Error())
				}
			}
		}
	}
	return h.WasmHooks.OnRecvPacketOverride(im, ctx, channelVersion, packet, relayer)
}
