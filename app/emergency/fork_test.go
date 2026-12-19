package emergency_test

import (
	"encoding/hex"
	"os"
	"testing"

	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	"github.com/stretchr/testify/suite"

	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"

	"github.com/CosmosContracts/juno/v31/app/emergency"
	"github.com/CosmosContracts/juno/v31/testutil"
)

// The malicious wasm is deliberately not in the repo, so the test writes
// CodeInfo entries straight into the wasm store with the checksums the fork
// expects.
var expectedCodes = map[uint64]string{
	5172: "75a07216077a000c2892f0dbbf119254858d2bc7b9ed450d0eea55ab11737b88",
	5173: "f7121e53aa36f0fff68d43ef44d0e0162650b12b510d7b8a46d0d76d2d0ac59a",
	5174: "5e00f3bacc4f04ddc5caf623f450f65eefdaa41eb25e0e267fbae9f47efce992",
	5175: "1758483b202e9ee94048833143935faca9dc362fadf327b89069e3b15332f971",
	5176: "75a07216077a000c2892f0dbbf119254858d2bc7b9ed450d0eea55ab11737b88",
	5177: "f7121e53aa36f0fff68d43ef44d0e0162650b12b510d7b8a46d0d76d2d0ac59a",
	5178: "5e00f3bacc4f04ddc5caf623f450f65eefdaa41eb25e0e267fbae9f47efce992",
	5179: "1758483b202e9ee94048833143935faca9dc362fadf327b89069e3b15332f971",
	5180: "384025790c98908de24912f220202b3d2af43c0841031e4ce63d86109868ee4c",
	5181: "08fda7536abcb652210878045e41eb5c52749ad669e86e63c377fe795b91e162",
}

const attacker = "juno1ehkynqdj9l0nrjmuem6rtwsluqned6g0ywzk6y"

type ForkTestSuite struct {
	testutil.KeeperTestHelper
}

func TestForkTestSuite(t *testing.T) {
	suite.Run(t, new(ForkTestSuite))
}

func (s *ForkTestSuite) SetupTest() {
	s.Setup()
}

func (s *ForkTestSuite) TestAppliesAtHaltHeight() {
	ctx := s.ctxAt("juno-1", emergency.HaltHeight)
	s.writeCodes(ctx, expectedCodes)
	wk := s.App.AppKeepers.WasmKeeper
	s.Require().Equal(wasmtypes.AccessTypeEverybody, wk.GetParams(ctx).CodeUploadAccess.Permission)

	s.Require().NoError(emergency.ApplyForkLogic(ctx, wk))

	params := wk.GetParams(ctx)
	s.Require().Equal(wasmtypes.AllowNobody, params.CodeUploadAccess)
	s.Require().Equal(wasmtypes.AccessTypeNobody, params.InstantiateDefaultPermission)
	for id := range expectedCodes {
		s.Require().Equal(wasmtypes.AllowNobody, wk.GetCodeInfo(ctx, id).InstantiateConfig, "code %d", id)
	}

	// a regular account can no longer upload code
	msg := wasmtypes.MsgStoreCodeFixture(func(m *wasmtypes.MsgStoreCode) {
		m.Sender = s.TestAccs[0].String()
	})
	_, err := s.App.MsgServiceRouter().Handler(msg)(ctx, msg)
	s.Require().ErrorIs(err, sdkerrors.ErrUnauthorized)

	// governance still can, and the new code is instantiable only by governance
	code, err := os.ReadFile("../../x/feeshare/keeper/testdata/reflect.wasm")
	s.Require().NoError(err)
	govMsg := wasmtypes.MsgStoreCodeFixture(func(m *wasmtypes.MsgStoreCode) {
		m.Sender = wk.GetAuthority()
		m.WASMByteCode = code
		m.InstantiatePermission = nil // use the chain default
	})
	rsp, err := s.App.MsgServiceRouter().Handler(govMsg)(ctx, govMsg)
	s.Require().NoError(err)
	var res wasmtypes.MsgStoreCodeResponse
	s.Require().NoError(s.App.AppCodec().Unmarshal(rsp.Data, &res))
	s.Require().Equal(wasmtypes.AccessTypeNobody, wk.GetCodeInfo(ctx, res.CodeID).InstantiateConfig.Permission)
}

func (s *ForkTestSuite) TestNoopElsewhere() {
	wk := s.App.AppKeepers.WasmKeeper
	for _, ctx := range []sdk.Context{
		s.ctxAt("juno-1", emergency.HaltHeight-1),
		s.ctxAt("juno-1", emergency.HaltHeight+1),
		s.ctxAt("uni-7", emergency.HaltHeight),
	} {
		before := wk.GetParams(ctx)
		// no codes written: would fail if the fork tried to run
		s.Require().NoError(emergency.ApplyForkLogic(ctx, wk))
		s.Require().Equal(before, wk.GetParams(ctx))
	}
}

func (s *ForkTestSuite) TestFailsWithoutWritesOnMismatch() {
	ctx := s.ctxAt("juno-1", emergency.HaltHeight)
	bad := map[uint64]string{}
	for id, sum := range expectedCodes {
		bad[id] = sum
	}
	bad[5181] = "0000000000000000000000000000000000000000000000000000000000000000"
	s.writeCodes(ctx, bad)
	wk := s.App.AppKeepers.WasmKeeper
	before := wk.GetParams(ctx)

	s.Require().ErrorContains(emergency.ApplyForkLogic(ctx, wk), "code 5181 has checksum")
	s.Require().Equal(before, wk.GetParams(ctx))
	s.Require().Equal(wasmtypes.AllowEverybody, wk.GetCodeInfo(ctx, 5172).InstantiateConfig)
}

func (s *ForkTestSuite) writeCodes(ctx sdk.Context, codes map[uint64]string) {
	store := ctx.KVStore(s.App.AppKeepers.GetKey(wasmtypes.StoreKey))
	for id, sum := range codes {
		hash, err := hex.DecodeString(sum)
		s.Require().NoError(err)
		info := wasmtypes.NewCodeInfo(hash, sdk.MustAccAddressFromBech32(attacker), wasmtypes.AllowEverybody)
		store.Set(wasmtypes.GetCodeKey(id), s.App.AppCodec().MustMarshal(&info))
	}
}

func (s *ForkTestSuite) ctxAt(chainID string, height int64) sdk.Context {
	return s.Ctx.WithChainID(chainID).WithBlockHeight(height)
}
