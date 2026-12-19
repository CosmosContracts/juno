package emergency

import (
	"encoding/hex"
	"errors"
	"fmt"

	wasmkeeper "github.com/CosmWasm/wasmd/x/wasm/keeper"
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"

	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"
)

// maliciousCodes maps each malicious code ID to its expected checksum. The
// fork logic checks every pair against state before changing anything.
var maliciousCodes = []struct {
	CodeID   uint64
	Checksum string
}{
	{5172, "75a07216077a000c2892f0dbbf119254858d2bc7b9ed450d0eea55ab11737b88"},
	{5173, "f7121e53aa36f0fff68d43ef44d0e0162650b12b510d7b8a46d0d76d2d0ac59a"},
	{5174, "5e00f3bacc4f04ddc5caf623f450f65eefdaa41eb25e0e267fbae9f47efce992"},
	{5175, "1758483b202e9ee94048833143935faca9dc362fadf327b89069e3b15332f971"},
	{5176, "75a07216077a000c2892f0dbbf119254858d2bc7b9ed450d0eea55ab11737b88"},
	{5177, "f7121e53aa36f0fff68d43ef44d0e0162650b12b510d7b8a46d0d76d2d0ac59a"},
	{5178, "5e00f3bacc4f04ddc5caf623f450f65eefdaa41eb25e0e267fbae9f47efce992"},
	{5179, "1758483b202e9ee94048833143935faca9dc362fadf327b89069e3b15332f971"},
	{5180, "384025790c98908de24912f220202b3d2af43c0841031e4ce63d86109868ee4c"},
	{5181, "08fda7536abcb652210878045e41eb5c52749ad669e86e63c377fe795b91e162"},
}

// ErrForkState is returned when the state does not match what the fork expects.
var ErrForkState = errors.New("emergency fork: unexpected state")

// ApplyForkLogic runs in PreBlock. It changes state exactly once: in block
// HaltHeight of juno-1, before any tx of that block runs. On any other chain
// or height it does nothing.
//
// It returns an error, which halts the chain again on every node alike, if the
// state does not match what the fix expects. That is safer than letting nodes
// diverge.
func ApplyForkLogic(ctx sdk.Context, wasmKeeper wasmkeeper.Keeper) error {
	if ctx.ChainID() != MainnetChainID || ctx.BlockHeight() != HaltHeight {
		return nil
	}

	// Check every malicious code ID against its expected checksum first, so
	// nothing is written unless all of them match.
	for _, c := range maliciousCodes {
		info := wasmKeeper.GetCodeInfo(ctx, c.CodeID)
		if info == nil {
			return fmt.Errorf("%w: code %d not found", ErrForkState, c.CodeID)
		}
		if got := hex.EncodeToString(info.CodeHash); got != c.Checksum {
			return fmt.Errorf("%w: code %d has checksum %s, expected %s", ErrForkState, c.CodeID, got, c.Checksum)
		}
	}

	// Code upload only by governance; new codes instantiable only by
	// governance unless the governance proposal that stores them says
	// otherwise. Governance bypasses both through GovAuthorizationPolicy.
	params := wasmKeeper.GetParams(ctx)
	params.CodeUploadAccess = wasmtypes.AllowNobody
	params.InstantiateDefaultPermission = wasmtypes.AccessTypeNobody
	if err := wasmKeeper.SetParams(ctx, params); err != nil {
		return fmt.Errorf("emergency fork: set wasm params: %w", err)
	}

	govAddr := authtypes.NewModuleAddress(govtypes.ModuleName)
	permKeeper := wasmkeeper.NewGovPermissionKeeper(wasmKeeper)
	for _, c := range maliciousCodes {
		if err := permKeeper.SetAccessConfig(ctx, c.CodeID, govAddr, wasmtypes.AllowNobody); err != nil {
			return fmt.Errorf("emergency fork: lock code %d: %w", c.CodeID, err)
		}
	}

	ctx.Logger().Info("applied emergency fork for juno-1 halt",
		"height", ctx.BlockHeight(),
		"code_upload_access", params.CodeUploadAccess.String(),
		"instantiate_default_permission", params.InstantiateDefaultPermission.String(),
		"locked_codes", len(maliciousCodes),
	)
	return nil
}
