package app_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	wasmkeeper "github.com/CosmWasm/wasmd/x/wasm/keeper"
	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	"github.com/stretchr/testify/suite"

	abci "github.com/cometbft/cometbft/abci/types"

	"github.com/cosmos/gogoproto/proto"
	ibchooks "github.com/cosmos/ibc-apps/modules/ibc-hooks/v10"
	icacontroller "github.com/cosmos/ibc-go/v10/modules/apps/27-interchain-accounts/controller/types"
	icatypes "github.com/cosmos/ibc-go/v10/modules/apps/27-interchain-accounts/types"
	"github.com/cosmos/ibc-go/v10/modules/apps/transfer/types"
	ibcchannel "github.com/cosmos/ibc-go/v10/modules/core/04-channel/types"
	porttypes "github.com/cosmos/ibc-go/v10/modules/core/05-port/types"
	ibcexported "github.com/cosmos/ibc-go/v10/modules/core/exported"

	"cosmossdk.io/math"
	storetypes "cosmossdk.io/store/types"
	"cosmossdk.io/x/feegrant"

	"github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/client/tx"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	txtypes "github.com/cosmos/cosmos-sdk/types/tx"
	"github.com/cosmos/cosmos-sdk/types/tx/signing"
	authsigning "github.com/cosmos/cosmos-sdk/x/auth/signing"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	vestingtypes "github.com/cosmos/cosmos-sdk/x/auth/vesting/types"
	"github.com/cosmos/cosmos-sdk/x/authz"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"
	govv1 "github.com/cosmos/cosmos-sdk/x/gov/types/v1"
	govv1beta1 "github.com/cosmos/cosmos-sdk/x/gov/types/v1beta1"
	slashingtypes "github.com/cosmos/cosmos-sdk/x/slashing/types"
	stakingkeeper "github.com/cosmos/cosmos-sdk/x/staking/keeper"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"

	"github.com/CosmosContracts/juno/v31/app/recoverylock"
	"github.com/CosmosContracts/juno/v31/app/recoverylock/core"
	"github.com/CosmosContracts/juno/v31/testutil"
	clocktypes "github.com/CosmosContracts/juno/v31/x/clock/types"
	cwhookstypes "github.com/CosmosContracts/juno/v31/x/cw-hooks/types"
	driptypes "github.com/CosmosContracts/juno/v31/x/drip/types"
	feemarkettypes "github.com/CosmosContracts/juno/v31/x/feemarket/types"
	feepaytypes "github.com/CosmosContracts/juno/v31/x/feepay/types"
	feesharetypes "github.com/CosmosContracts/juno/v31/x/feeshare/types"
	tokenfactorykeeper "github.com/CosmosContracts/juno/v31/x/tokenfactory/keeper"
	tokenfactorytypes "github.com/CosmosContracts/juno/v31/x/tokenfactory/types"
)

var errTestAcknowledgement = errors.New("test acknowledgement")

type recoveryLockSuite struct {
	testutil.KeeperTestHelper
	listed, payer, recovery, other sdk.AccAddress
}

// recvRecorder stands in for the transfer app under ibc-hooks: it records
// whether a packet reached it and fails it.
type recvRecorder struct {
	porttypes.IBCModule
	called bool
}

func (r *recvRecorder) OnRecvPacket(sdk.Context, string, ibcchannel.Packet, sdk.AccAddress) ibcexported.Acknowledgement {
	r.called = true
	return ibcchannel.NewErrorAcknowledgement(errTestAcknowledgement)
}

func TestRecoveryLockApp(t *testing.T) {
	suite.Run(t, new(recoveryLockSuite))
}

func (s *recoveryLockSuite) SetupTest() {
	s.Setup()
	s.listed, s.payer, s.recovery = s.TestAccs[0], s.TestAccs[1], s.TestAccs[2]
	s.other = sdk.AccAddress(secp256k1.GenPrivKey().PubKey().Address())
	cfg, err := core.NewConfig([][]byte{s.listed}, s.recovery, [][]byte{s.payer}, 2, s.Ctx.BlockTime().Add(63*24*time.Hour).Unix())
	s.Require().NoError(err)
	s.App.AppKeepers.RecoveryLock.Cfg = cfg
}

func (s *recoveryLockSuite) TestMessagePolicy() {
	ctx := s.Ctx.WithBlockHeight(2)
	sender, recovery, other := s.listed.String(), s.recovery.String(), s.other.String()
	val := sdk.ValAddress(s.other).String()
	fee := sdk.NewCoins(sdk.NewInt64Coin("ujuno", 100000))
	send := &banktypes.MsgSend{FromAddress: sender, ToAddress: recovery, Amount: fee}
	badSend := &banktypes.MsgSend{FromAddress: sender, ToAddress: other, Amount: fee}
	execute := func(body string, funds sdk.Coins) *wasmtypes.MsgExecuteContract {
		return &wasmtypes.MsgExecuteContract{Sender: sender, Contract: other, Msg: []byte(body), Funds: funds}
	}
	transfer := fmt.Sprintf(`{"transfer":{"recipient":%q,"amount":"1"}}`, recovery)
	multi := &banktypes.MsgMultiSend{Inputs: []banktypes.Input{{Address: sender, Coins: fee}}, Outputs: []banktypes.Output{{Address: recovery, Coins: fee}}}
	changeReceiver := &distrtypes.MsgSetWithdrawAddress{DelegatorAddress: sender, WithdrawAddress: recovery}
	undelegate := &stakingtypes.MsgUndelegate{DelegatorAddress: sender, ValidatorAddress: val, Amount: fee[0]}
	cancel := &stakingtypes.MsgCancelUnbondingDelegation{DelegatorAddress: sender, ValidatorAddress: val, Amount: fee[0], CreationHeight: 1}
	withdraw := &distrtypes.MsgWithdrawDelegatorReward{DelegatorAddress: sender, ValidatorAddress: val}
	commission := &distrtypes.MsgWithdrawValidatorCommission{ValidatorAddress: sdk.ValAddress(s.listed).String()}

	for _, msg := range []sdk.Msg{
		send, multi, changeReceiver,
		&distrtypes.MsgSetWithdrawAddress{DelegatorAddress: sender, WithdrawAddress: sender},
		undelegate, cancel, withdraw, commission,
		execute(transfer, nil),
		execute(fmt.Sprintf(`{"transfer_nft":{"recipient":%q,"token_id":"42"}}`, recovery), nil),
		execute(fmt.Sprintf(`{"decrease_allowance":{"spender":%q,"amount":"1"}}`, other), nil),
		execute(fmt.Sprintf(`{"revoke":{"spender":%q,"token_id":"42"}}`, other), nil),
		execute(fmt.Sprintf(`{"revoke_all":{"operator":%q}}`, other), nil),
	} {
		s.Run(sdk.MsgTypeURL(msg), func() {
			s.Require().NoError(s.policy(ctx, msg, s.payer, nil, fee))
		})
	}

	multi.Outputs = append(multi.Outputs, banktypes.Output{Address: other, Coins: fee})
	changeReceiver.WithdrawAddress = other
	nested := authz.NewMsgExec(s.other, []sdk.Msg{send})
	for _, msg := range []sdk.Msg{
		badSend, multi, changeReceiver, &nested,
		&banktypes.MsgUpdateParams{Authority: sender}, &banktypes.MsgSetSendEnabled{Authority: sender},
		&vestingtypes.MsgCreateVestingAccount{FromAddress: sender}, &vestingtypes.MsgCreatePermanentLockedAccount{FromAddress: sender},
		&vestingtypes.MsgCreatePeriodicVestingAccount{FromAddress: sender},
		&stakingtypes.MsgDelegate{DelegatorAddress: sender, ValidatorAddress: val, Amount: fee[0]},
		&stakingtypes.MsgCreateValidator{ValidatorAddress: sdk.ValAddress(s.listed).String(), Value: fee[0]},
		&stakingtypes.MsgEditValidator{ValidatorAddress: sdk.ValAddress(s.listed).String()},
		&stakingtypes.MsgBeginRedelegate{DelegatorAddress: sender, ValidatorSrcAddress: val, Amount: fee[0]},
		&stakingtypes.MsgUpdateParams{Authority: sender},
		&slashingtypes.MsgUnjail{ValidatorAddr: sdk.ValAddress(s.listed).String()},
		&distrtypes.MsgCommunityPoolSpend{Authority: sender},
		&distrtypes.MsgFundCommunityPool{Depositor: sender},
		&distrtypes.MsgDepositValidatorRewardsPool{Depositor: sender, ValidatorAddress: val},
		&authz.MsgGrant{Granter: sender}, &authz.MsgRevoke{Granter: sender},
		&types.MsgTransfer{Sender: sender}, &ibcchannel.MsgRecvPacket{Signer: sender},
		&icacontroller.MsgRegisterInterchainAccount{Owner: sender}, &icacontroller.MsgSendTx{Owner: sender},
		&feegrant.MsgGrantAllowance{Granter: sender}, &feegrant.MsgRevokeAllowance{Granter: sender},
		&feegrant.MsgPruneAllowances{Pruner: sender},
		execute(transfer, fee), execute(fmt.Sprintf(`{"transfer":{"recipient":%q,"amount":"1"}}`, other), nil),
		execute(`{"transfer":{},"transfer":{}}`, nil),
		&wasmtypes.MsgInstantiateContract{Sender: sender}, &wasmtypes.MsgInstantiateContract2{Sender: sender},
		&wasmtypes.MsgStoreAndInstantiateContract{Authority: sender},
		&wasmtypes.MsgStoreAndMigrateContract{Authority: sender},
		&wasmtypes.MsgSudoContract{Authority: sender},
		&wasmtypes.MsgStoreCode{Sender: sender}, &wasmtypes.MsgMigrateContract{Sender: sender},
		&wasmtypes.MsgUpdateAdmin{Sender: sender}, &wasmtypes.MsgClearAdmin{Sender: sender},
		&tokenfactorytypes.MsgCreateDenom{Sender: sender}, &tokenfactorytypes.MsgMint{Sender: sender, Amount: fee[0]},
		&tokenfactorytypes.MsgBurn{Sender: sender, Amount: fee[0]}, &tokenfactorytypes.MsgChangeAdmin{Sender: sender},
		&tokenfactorytypes.MsgForceTransfer{Sender: sender, Amount: fee[0]}, &tokenfactorytypes.MsgSetDenomMetadata{Sender: sender},
		&govv1.MsgSubmitProposal{Proposer: sender}, &govv1.MsgDeposit{Depositor: sender}, &govv1.MsgVote{Voter: sender},
		&govv1beta1.MsgSubmitProposal{Proposer: sender}, &govv1beta1.MsgDeposit{Depositor: sender}, &govv1beta1.MsgVote{Voter: sender},
		&feepaytypes.MsgFundFeePayContract{SenderAddress: sender}, &feepaytypes.MsgUnregisterFeePayContract{SenderAddress: sender},
		&feepaytypes.MsgRegisterFeePayContract{SenderAddress: sender}, &feepaytypes.MsgUpdateFeePayContractWalletLimit{SenderAddress: sender},
		&feesharetypes.MsgRegisterFeeShare{DeployerAddress: sender}, &feesharetypes.MsgUpdateFeeShare{DeployerAddress: sender},
		&feesharetypes.MsgCancelFeeShare{DeployerAddress: sender},
		&driptypes.MsgDistributeTokens{SenderAddress: sender},
		&clocktypes.MsgRegisterClockContract{SenderAddress: sender}, &clocktypes.MsgUnregisterClockContract{SenderAddress: sender},
		&clocktypes.MsgUnjailClockContract{SenderAddress: sender},
		&cwhookstypes.MsgRegisterContract{SenderAddress: sender}, &cwhookstypes.MsgUnregisterContract{SenderAddress: sender},
	} {
		s.Run(sdk.MsgTypeURL(msg), func() {
			s.Require().ErrorIs(s.policy(ctx, msg, s.payer, nil, fee), recoverylock.ErrLocked)
		})
	}

	first := &banktypes.MsgSend{FromAddress: s.payer.String(), ToAddress: other, Amount: fee}
	s.Require().ErrorIs(s.policyTx(ctx, nil, nil, fee, first, send), recoverylock.ErrLocked)
	s.Require().NoError(s.policyTx(ctx, s.payer, nil, fee, first, send))
	s.Require().ErrorIs(s.policy(ctx, send, nil, nil, fee), recoverylock.ErrLocked)
	s.Require().ErrorIs(s.policy(ctx, send, s.other, nil, fee), recoverylock.ErrLocked)
	s.Require().ErrorIs(s.policy(ctx, send, s.payer, nil, nil), recoverylock.ErrLocked)
	s.Require().ErrorIs(s.policy(ctx, send, s.payer, nil, sdk.NewCoins(sdk.NewInt64Coin("stake", 1))), recoverylock.ErrLocked)
	s.Require().ErrorIs(s.policy(ctx, send, s.payer, s.other, fee), recoverylock.ErrLocked)
	unlisted := &banktypes.MsgSend{FromAddress: other, ToAddress: sender, Amount: fee}
	// A listed granter of an unlisted transaction is refused where the fee
	// handler spends the allowance (TestUnusedListedGranterParity).
	s.Require().NoError(s.policy(ctx, unlisted, s.payer, s.listed, fee))
	s.Require().ErrorIs(s.policy(ctx, unlisted, s.listed, nil, fee), recoverylock.ErrLocked)
	s.Require().NoError(s.policy(ctx, unlisted, s.payer, s.other, fee))
	s.Require().NoError(s.policy(s.Ctx, badSend, nil, nil, fee))

	d := s.App.AppKeepers.DistrKeeper
	s.Require().NoError(d.SetDelegatorWithdrawAddr(ctx, s.listed, s.other))
	for _, msg := range []sdk.Msg{undelegate, cancel, withdraw, commission} {
		s.Require().ErrorIs(s.policy(ctx, msg, s.payer, nil, fee), recoverylock.ErrLocked)
	}
	router := recoverylock.Router{Inner: s.App.MsgServiceRouter(), L: s.App.AppKeepers.RecoveryLock}
	_, err := router.Handler(send)(ctx, send)
	s.Require().ErrorIs(err, recoverylock.ErrLocked)
	_, err = router.HandlerByTypeURL(sdk.MsgTypeURL(send))(ctx, send)
	s.Require().ErrorIs(err, recoverylock.ErrLocked)
}

func (s *recoveryLockSuite) TestCW20AllowancePolicy() {
	ctx := s.Ctx.WithBlockHeight(2)
	listed, spender, recovery := s.listed.String(), s.other.String(), s.recovery.String()
	contract := sdk.AccAddress(bytes.Repeat([]byte{7}, 32)).String()
	transfer := func(owner, recipient string) string {
		return fmt.Sprintf(`{"transfer_from":{"owner":%q,"recipient":%q,"amount":"1"}}`, owner, recipient)
	}
	send := func(to string) string {
		return fmt.Sprintf(`{"send_from":{"owner":%q,"contract":%q,"amount":"1","msg":"e30="}}`, listed, to)
	}
	for _, tc := range []struct {
		name, body string
		denied     bool
	}{
		{"transfer_from to recovery", transfer(listed, recovery), false},
		{"transfer_from to recovery in upper case", transfer(listed, strings.ToUpper(recovery)), false},
		{"transfer_from to another address", transfer(listed, spender), true},
		{"transfer_from to the contract", transfer(listed, contract), true},
		{"transfer_from without recipient", fmt.Sprintf(`{"transfer_from":{"owner":%q,"amount":"1"}}`, listed), true},
		{"transfer_from with upper case owner", transfer(strings.ToUpper(listed), spender), true},
		{"transfer_from with extra fields and numeric amount", fmt.Sprintf(`{"transfer_from":{"owner":%q,"recipient":%q,"amount":1,"extra":true}}`, listed, spender), true},
		{"transfer_from next to another key", fmt.Sprintf(`{"other":{},"transfer_from":{"owner":%q,"recipient":%q,"amount":"1"}}`, listed, spender), true},
		{"send_from to recovery", send(recovery), false},
		{"send_from to another address", send(spender), true},
		{"send_from to the contract", send(contract), true},
		{"burn_from", fmt.Sprintf(`{"burn_from":{"owner":%q,"amount":"1"}}`, listed), true},
		{"burn_from without amount", fmt.Sprintf(`{"burn_from":{"owner":%q}}`, listed), true},
		{"unlisted owner transfer_from", transfer(spender, spender), false},
		{"unlisted owner burn_from", fmt.Sprintf(`{"burn_from":{"owner":%q,"amount":"1"}}`, spender), false},
		{"transfer naming a listed owner", fmt.Sprintf(`{"transfer":{"owner":%q,"recipient":%q,"amount":"1"}}`, listed, spender), false},
		{"other message with a listed owner", fmt.Sprintf(`{"custom":{"owner":%q}}`, listed), false},
		{"owner that is not a string", fmt.Sprintf(`{"transfer_from":{"owner":[%q],"recipient":%q,"amount":"1"}}`, listed, spender), false},
		{"body that is not an object", `{"transfer_from":"x"}`, false},
		{"message that is not an object", fmt.Sprintf(`[%q]`, listed), false},
	} {
		s.Run(tc.name, func() {
			execute := &wasmtypes.MsgExecuteContract{Sender: spender, Contract: contract, Msg: []byte(tc.body)}
			inner := authz.NewMsgExec(s.other, []sdk.Msg{execute})
			outer := authz.NewMsgExec(s.other, []sdk.Msg{&inner})
			before, expired := ctx.WithBlockHeight(1), ctx.WithBlockTime(ctx.BlockTime().Add(63*24*time.Hour))

			// Ante: the execute itself and wrapped in two authz levels.
			for _, msg := range []sdk.Msg{execute, &outer} {
				err := s.policy(ctx, msg, nil, nil, nil)
				if tc.denied {
					s.Assert().ErrorIs(err, recoverylock.ErrLocked)
					s.Assert().ErrorContains(err, "listed owner may only move tokens to the recovery address")
				} else {
					s.Assert().NoError(err)
				}
				s.Assert().NoError(s.policy(before, msg, nil, nil, nil))
				s.Assert().NoError(s.policy(expired, msg, nil, nil, nil))
			}

			// Internal dispatch: the guarded router, and the app's authz
			// keeper, which dispatches through it.
			router := recoverylock.Router{Inner: s.App.MsgServiceRouter(), L: s.App.AppKeepers.RecoveryLock}
			authzKeeper := s.App.AppKeepers.AuthzKeeper
			for _, c := range []sdk.Context{ctx, before, expired} {
				_, routed := router.Handler(execute)(c, execute)
				_, dispatched := authzKeeper.DispatchActions(c, s.other, []sdk.Msg{execute})
				for _, err := range []error{routed, dispatched} {
					s.Require().Error(err) // there is no contract at that address
					if tc.denied && c.BlockHeight() == ctx.BlockHeight() && c.BlockTime().Equal(ctx.BlockTime()) {
						s.Assert().ErrorIs(err, recoverylock.ErrLocked)
					} else {
						s.Assert().NotErrorIs(err, recoverylock.ErrLocked)
						s.Assert().ErrorContains(err, "no such contract")
					}
				}
			}

			// ibc-hooks: an ICS-20 packet whose memo calls the contract.
			hooks, ok := s.App.AppKeepers.HooksICS4Wrapper.Hooks.(ibchooks.OnRecvPacketOverrideHooks)
			s.Require().True(ok)
			data := types.FungibleTokenPacketData{
				Denom: "uatom", Amount: "1", Sender: "cosmos1qyqszqgpqyqszqgpqyqszqgpqyqszqgpjnp7du", Receiver: contract,
				Memo: fmt.Sprintf(`{"wasm":{"contract":%q,"msg":%s}}`, contract, tc.body),
			}
			raw, err := json.Marshal(data)
			s.Require().NoError(err)
			packet := ibcchannel.Packet{DestinationPort: types.PortID, DestinationChannel: "channel-0", Data: raw}
			for _, c := range []sdk.Context{ctx, before, expired} {
				app := &recvRecorder{}
				im := ibchooks.NewIBCMiddleware(app, &s.App.AppKeepers.HooksICS4Wrapper)
				ack := hooks.OnRecvPacketOverride(im, c, types.V1, packet, s.payer)
				s.Assert().False(ack.Success())
				locked := tc.denied && c.BlockHeight() == ctx.BlockHeight() && c.BlockTime().Equal(ctx.BlockTime())
				// A refused packet never reaches the transfer app; any other
				// packet goes on to ibc-hooks as before (which refuses a
				// memo msg that is not a JSON object before the transfer).
				s.Assert().Equal(!locked && strings.HasPrefix(tc.body, "{"), app.called)
			}
		})
	}
}

// TestContractExitPolicy checks the contract exit rule with contracts in the
// app's wasm store: the code of one is registered as a wyndex-stake exit
// code, the other code is not registered. While the lock is active the
// listed wallet's exits of the registered contract pass the ante handler and
// every refused variant fails; before activation and at expiry the lock does
// not touch any of them.
func (s *recoveryLockSuite) TestContractExitPolicy() {
	exitCode, err := os.ReadFile("../x/clock/keeper/testdata/clock_example.wasm")
	s.Require().NoError(err)
	otherCode, err := os.ReadFile("../x/clock/keeper/testdata/cw_testburn.wasm")
	s.Require().NoError(err)
	exitContract := s.storeAndInstantiate(exitCode)
	otherContract := s.storeAndInstantiate(otherCode)
	sum := sha256.Sum256(exitCode)
	s.Require().NoError(s.App.AppKeepers.RecoveryLock.Cfg.AddExitCode(sum[:], "wyndex-stake"))

	ctx := s.Ctx.WithBlockHeight(2)
	before, expired := ctx.WithBlockHeight(1), ctx.WithBlockTime(ctx.BlockTime().Add(63*24*time.Hour))
	listed, recovery, other := s.listed.String(), s.recovery.String(), s.other.String()
	fee := sdk.NewCoins(sdk.NewInt64Coin("ujuno", 100000))
	execute := func(contract, body string, funds sdk.Coins) *wasmtypes.MsgExecuteContract {
		return &wasmtypes.MsgExecuteContract{Sender: listed, Contract: contract, Msg: []byte(body), Funds: funds}
	}
	for _, body := range []string{
		`{"unbond":{"tokens":"1","unbonding_period":2592000}}`,
		`{"claim":{}}`,
		`{"withdraw_rewards":{}}`,
		fmt.Sprintf(`{"withdraw_rewards":{"receiver":%q}}`, listed),
		fmt.Sprintf(`{"withdraw_rewards":{"owner":null,"receiver":%q}}`, recovery),
	} {
		s.Run("allowed "+body, func() {
			for _, c := range []sdk.Context{ctx, before, expired} {
				s.Require().NoError(s.policy(c, execute(exitContract, body, nil), s.payer, nil, fee))
			}
		})
	}

	exit := execute(exitContract, `{"claim":{}}`, nil)
	nested := authz.NewMsgExec(s.other, []sdk.Msg{exit})
	for _, tc := range []struct {
		name string
		msg  sdk.Msg
		want string
	}{
		{"funds attached", execute(exitContract, `{"claim":{}}`, fee), "contract execute with funds is not allowed"},
		{"unknown code", execute(otherContract, `{"claim":{}}`, nil), `"claim" is not allowed`},
		{"no contract", execute(other, `{"claim":{}}`, nil), `"claim" is not allowed`},
		{"receiver another address", execute(exitContract, fmt.Sprintf(`{"withdraw_rewards":{"receiver":%q}}`, other), nil), "may only be the wallet or the recovery address"},
		{"receiver the contract", execute(exitContract, fmt.Sprintf(`{"withdraw_rewards":{"receiver":%q}}`, exitContract), nil), "may only be the wallet or the recovery address"},
		{"owner set", execute(exitContract, fmt.Sprintf(`{"withdraw_rewards":{"owner":%q}}`, listed), nil), "must be absent"},
		{"non-exit message", execute(exitContract, fmt.Sprintf(`{"delegate_withdrawal":{"delegated":%q}}`, other), nil), "not an exit message"},
		{"stake", execute(exitContract, `{"receive":{"sender":"x","amount":"1","msg":"e30="}}`, nil), "not an exit message"},
		{"extra field", execute(exitContract, fmt.Sprintf(`{"claim":{"recipient":%q}}`, other), nil), "is not allowed"},
		{"wrapped in authz", &nested, "listed accounts require a top-level recovery message"},
	} {
		s.Run("refused "+tc.name, func() {
			err := s.policy(ctx, tc.msg, s.payer, nil, fee)
			s.Require().ErrorIs(err, recoverylock.ErrLocked)
			s.Require().ErrorContains(err, tc.want)
			s.Require().NoError(s.policy(before, tc.msg, s.payer, nil, fee))
			s.Require().NoError(s.policy(expired, tc.msg, s.payer, nil, fee))
		})
	}

	// Internal dispatch stays closed to listed signers while active; before
	// activation and at expiry the message reaches the contract, which
	// refuses the unknown message as on v31.0.0.
	router := recoverylock.Router{Inner: s.App.MsgServiceRouter(), L: s.App.AppKeepers.RecoveryLock}
	_, err = router.Handler(exit)(ctx, exit)
	s.Require().ErrorIs(err, recoverylock.ErrLocked)
	for _, c := range []sdk.Context{before, expired} {
		cached, _ := c.CacheContext()
		_, err = router.Handler(exit)(cached, exit)
		s.Require().Error(err)
		s.Require().NotErrorIs(err, recoverylock.ErrLocked)
	}
}

// TestContractExitMigratedInTx checks that a listed wallet's claim from a
// cw20-stake contract whose code checksum is in exit_codes is refused when an
// earlier message of the same transaction migrates the contract to a code
// that is not, and runs without that message.
func (s *recoveryLockSuite) TestContractExitMigratedInTx() {
	before := s.Ctx // height 1, before activation
	gov := authtypes.NewModuleAddress(govtypes.ModuleName)
	ck := wasmkeeper.NewGovPermissionKeeper(s.App.AppKeepers.WasmKeeper)
	store := func(path string) (uint64, []byte) {
		code, err := os.ReadFile(path)
		s.Require().NoError(err)
		id, sum, err := ck.Create(before, gov, code, &wasmtypes.AccessConfig{Permission: wasmtypes.AccessTypeEverybody})
		s.Require().NoError(err)
		return id, sum
	}
	// This test uses a real cw20-base v1.1.2 contract
	// (recoverylock/testdata/cw20_base_v1.1.2.wasm, the cw20_base.wasm release
	// asset of CosmWasm/cw-plus v1.1.2, sha256
	// b29237070ebbc51c1130718cf1269d1b7fa4bdebef08edfe491c173e2eb31e4e).
	tokenCode, _ := store("recoverylock/testdata/cw20_base_v1.1.2.wasm")
	stakeCode, stakeSum := store("../interchaintest/contracts/cw20_stake.wasm")
	otherCode, _ := store("../interchaintest/contracts/clock_example_migrate.wasm")
	s.Require().NoError(s.App.AppKeepers.RecoveryLock.Cfg.AddExitCode(stakeSum, "cw20-stake"))

	adminKey := secp256k1.GenPrivKey()
	admin := sdk.AccAddress(adminKey.PubKey().Address())
	listed := s.listed.String()
	token, _, err := ck.Instantiate(before, tokenCode, gov, nil, []byte(fmt.Sprintf(`{"name":"Token","symbol":"TKN","decimals":6,"initial_balances":[{"address":%q,"amount":"100"}]}`, listed)), "token", nil)
	s.Require().NoError(err)
	stake, _, err := ck.Instantiate(before, stakeCode, gov, admin, []byte(fmt.Sprintf(`{"token_address":%q,"unstaking_duration":{"height":1}}`, token.String())), "stake", nil)
	s.Require().NoError(err)
	// The wallet stakes and unstakes before activation; the claim matures
	// one block later.
	for _, setup := range []struct {
		contract sdk.AccAddress
		msg      string
	}{
		{token, fmt.Sprintf(`{"send":{"contract":%q,"amount":"100","msg":"eyJzdGFrZSI6e319"}}`, stake.String())},
		{stake, `{"unstake":{"amount":"100"}}`},
	} {
		_, err := ck.Execute(before, setup.contract, s.listed, []byte(setup.msg), nil)
		s.Require().NoError(err)
	}
	for _, addr := range []sdk.AccAddress{admin, s.listed, s.payer} {
		s.FundAcc(addr, sdk.NewCoins(sdk.NewInt64Coin("ujuno", 10_000_000)))
	}
	s.enableFeeMarket()
	s.Commit()

	balance := func() string {
		ctx := s.App.NewUncachedContext(false, s.Ctx.BlockHeader())
		res, err := s.App.AppKeepers.WasmKeeper.QuerySmart(ctx, token, []byte(fmt.Sprintf(`{"balance":{"address":%q}}`, listed)))
		s.Require().NoError(err)
		var out struct {
			Balance string `json:"balance"`
		}
		s.Require().NoError(json.Unmarshal(res, &out))
		return out.Balance
	}
	codeOf := func() uint64 {
		ctx := s.App.NewUncachedContext(false, s.Ctx.BlockHeader())
		return s.App.AppKeepers.WasmKeeper.GetContractInfo(ctx, stake).CodeID
	}
	claim := &wasmtypes.MsgExecuteContract{Sender: listed, Contract: stake.String(), Msg: []byte(`{"claim":{}}`)}
	migrate := &wasmtypes.MsgMigrateContract{Sender: admin.String(), Contract: stake.String(), CodeID: otherCode, Msg: []byte(`{}`)}
	deliver := func(keys []cryptotypes.PrivKey, msgs ...sdk.Msg) *abci.ExecTxResult {
		b := s.App.TxConfig().NewTxBuilder()
		s.Require().NoError(b.SetMsgs(msgs...))
		b.SetGasLimit(3_000_000)
		b.SetFeeAmount(sdk.NewCoins(sdk.NewInt64Coin("ujuno", 300_000)))
		b.SetFeePayer(s.payer)
		raw := s.sign(b, keys...)
		results, err := s.App.FinalizeBlock(&abci.RequestFinalizeBlock{
			Height: s.Ctx.BlockHeight(), Time: s.Ctx.BlockTime(), Txs: [][]byte{raw},
		})
		s.Require().NoError(err)
		s.Require().Len(results.TxResults, 1)
		_, err = s.App.Commit()
		s.Require().NoError(err)
		ctx := s.App.NewUncachedContext(false, s.Ctx.BlockHeader())
		s.Ctx = ctx.WithBlockHeight(ctx.BlockHeight() + 1).WithBlockTime(ctx.BlockTime().Add(time.Second))
		return results.TxResults[0]
	}

	refused := deliver([]cryptotypes.PrivKey{adminKey, s.TestPrivKeys[0], s.TestPrivKeys[1]}, migrate, claim)
	s.Require().Equal("recoverylock", refused.Codespace, refused.Log)
	s.Require().Contains(refused.Log, "message index: 1")
	s.Require().Contains(refused.Log, `"claim" is not allowed`)
	s.Require().Equal("0", balance())
	s.Require().Equal(stakeCode, codeOf())

	included := deliver([]cryptotypes.PrivKey{s.TestPrivKeys[0], s.TestPrivKeys[1]}, claim)
	s.Require().Zero(included.Code, included.Log)
	s.Require().Equal("100", balance())
}

// TestDelegatedRewardsPolicy checks that an unlisted delegate cannot
// withdraw a listed owner's rewards to anywhere but the owner or the
// recovery address, on every path a contract execute takes.
func (s *recoveryLockSuite) TestDelegatedRewardsPolicy() {
	ctx := s.Ctx.WithBlockHeight(2)
	before, expired := ctx.WithBlockHeight(1), ctx.WithBlockTime(ctx.BlockTime().Add(63*24*time.Hour))
	listed, delegate, recovery := s.listed.String(), s.other.String(), s.recovery.String()
	contract := sdk.AccAddress(bytes.Repeat([]byte{8}, 32)).String()
	for _, tc := range []struct {
		name, body string
		denied     bool
	}{
		{"to the delegate", fmt.Sprintf(`{"withdraw_rewards":{"owner":%q,"receiver":%q}}`, listed, delegate), true},
		{"receiver absent", fmt.Sprintf(`{"withdraw_rewards":{"owner":%q}}`, listed), true},
		{"to the recovery address", fmt.Sprintf(`{"withdraw_rewards":{"owner":%q,"receiver":%q}}`, listed, recovery), false},
		{"to the owner", fmt.Sprintf(`{"withdraw_rewards":{"owner":%q,"receiver":%q}}`, listed, listed), false},
		{"unlisted owner", fmt.Sprintf(`{"withdraw_rewards":{"owner":%q,"receiver":%q}}`, delegate, delegate), false},
	} {
		s.Run(tc.name, func() {
			execute := &wasmtypes.MsgExecuteContract{Sender: delegate, Contract: contract, Msg: []byte(tc.body)}
			inner := authz.NewMsgExec(s.other, []sdk.Msg{execute})
			for _, msg := range []sdk.Msg{execute, &inner} {
				err := s.policy(ctx, msg, nil, nil, nil)
				if tc.denied {
					s.Assert().ErrorIs(err, recoverylock.ErrLocked)
					s.Assert().ErrorContains(err, "withdraw_rewards of a listed owner")
				} else {
					s.Assert().NoError(err)
				}
				s.Assert().NoError(s.policy(before, msg, nil, nil, nil))
				s.Assert().NoError(s.policy(expired, msg, nil, nil, nil))
			}
			router := recoverylock.Router{Inner: s.App.MsgServiceRouter(), L: s.App.AppKeepers.RecoveryLock}
			for _, c := range []sdk.Context{ctx, before, expired} {
				_, err := router.Handler(execute)(c, execute)
				s.Require().Error(err) // there is no contract at that address
				if tc.denied && c.BlockHeight() == ctx.BlockHeight() && c.BlockTime().Equal(ctx.BlockTime()) {
					s.Assert().ErrorIs(err, recoverylock.ErrLocked)
				} else {
					s.Assert().ErrorContains(err, "no such contract")
				}
			}
			hooks, ok := s.App.AppKeepers.HooksICS4Wrapper.Hooks.(ibchooks.OnRecvPacketOverrideHooks)
			s.Require().True(ok)
			data := types.FungibleTokenPacketData{
				Denom: "uatom", Amount: "1", Sender: "cosmos1qyqszqgpqyqszqgpqyqszqgpqyqszqgpjnp7du", Receiver: contract,
				Memo: fmt.Sprintf(`{"wasm":{"contract":%q,"msg":%s}}`, contract, tc.body),
			}
			raw, err := json.Marshal(data)
			s.Require().NoError(err)
			packet := ibcchannel.Packet{DestinationPort: types.PortID, DestinationChannel: "channel-0", Data: raw}
			for _, c := range []sdk.Context{ctx, before, expired} {
				app := &recvRecorder{}
				im := ibchooks.NewIBCMiddleware(app, &s.App.AppKeepers.HooksICS4Wrapper)
				ack := hooks.OnRecvPacketOverride(im, c, types.V1, packet, s.payer)
				s.Assert().False(ack.Success())
				locked := tc.denied && c.BlockHeight() == ctx.BlockHeight() && c.BlockTime().Equal(ctx.BlockTime())
				s.Assert().Equal(!locked, app.called)
			}
		})
	}
}

// TestCW721ApprovalPolicy runs a real cw721-base v0.16.0 contract
// (recoverylock/testdata/cw721_base_v0.16.0.wasm, the cw721_base.wasm release
// asset of CosmWasm/cw-nfts v0.16.0, sha256
// d5fa68c6dcf210fd14e556a21d2f7a4976933da33caa97348ad99e0ec4373d9f). Before
// activation the listed wallet approves a spender for one token and makes
// another address an operator of all its tokens; an unlisted owner approves
// the same spender. While the lock is active, these approvals may move or
// burn a listed owner's token only to the recovery address; the unlisted
// owner's approval works as before.
func (s *recoveryLockSuite) TestCW721ApprovalPolicy() {
	before := s.Ctx // height 1, before activation
	ctx := s.Ctx.WithBlockHeight(2)
	expired := ctx.WithBlockTime(ctx.BlockTime().Add(63 * 24 * time.Hour))
	spender, operator, unlisted, strangerAddr := s.other, newAddr(), newAddr(), newAddr()
	gov := authtypes.NewModuleAddress(govtypes.ModuleName)
	ck := wasmkeeper.NewGovPermissionKeeper(s.App.AppKeepers.WasmKeeper)
	code, err := os.ReadFile("recoverylock/testdata/cw721_base_v0.16.0.wasm")
	s.Require().NoError(err)
	codeID, _, err := ck.Create(before, gov, code, &wasmtypes.AccessConfig{Permission: wasmtypes.AccessTypeEverybody})
	s.Require().NoError(err)
	nft, _, err := ck.Instantiate(before, codeID, gov, gov, []byte(fmt.Sprintf(`{"name":"N","symbol":"NFT","minter":%q}`, gov.String())), "nft", nil)
	s.Require().NoError(err)
	for _, setup := range []struct {
		sender sdk.AccAddress
		msg    string
	}{
		{gov, fmt.Sprintf(`{"mint":{"token_id":"L1","owner":%q}}`, s.listed.String())},
		{gov, fmt.Sprintf(`{"mint":{"token_id":"L2","owner":%q}}`, s.listed.String())},
		{gov, fmt.Sprintf(`{"mint":{"token_id":"U1","owner":%q}}`, unlisted.String())},
		{s.listed, fmt.Sprintf(`{"approve":{"spender":%q,"token_id":"L1"}}`, spender.String())},
		{s.listed, fmt.Sprintf(`{"approve_all":{"operator":%q}}`, operator.String())},
		{unlisted, fmt.Sprintf(`{"approve":{"spender":%q,"token_id":"U1"}}`, spender.String())},
	} {
		_, err := ck.Execute(before, nft, setup.sender, []byte(setup.msg), nil)
		s.Require().NoError(err)
	}
	noContract := sdk.AccAddress(bytes.Repeat([]byte{7}, 32))
	recovery, stranger := s.recovery.String(), strangerAddr.String()
	transfer := func(token, to string) string {
		return fmt.Sprintf(`{"transfer_nft":{"recipient":%q,"token_id":%q}}`, to, token)
	}
	send := func(to string) string {
		return fmt.Sprintf(`{"send_nft":{"contract":%q,"token_id":"L1","msg":"e30="}}`, to)
	}
	for _, tc := range []struct {
		name     string
		sender   sdk.AccAddress
		contract sdk.AccAddress
		body     string
		denied   bool
		valid    bool // the contract executes it without the lock
	}{
		{"transfer_nft to a stranger", spender, nft, transfer("L1", stranger), true, true},
		{"transfer_nft to recovery", spender, nft, transfer("L1", recovery), false, true},
		{"transfer_nft to recovery in upper case", spender, nft, transfer("L1", strings.ToUpper(recovery)), false, false},
		{"send_nft to a stranger", spender, nft, send(stranger), true, false},
		{"send_nft to recovery", spender, nft, send(recovery), false, false},
		{"burn", spender, nft, `{"burn":{"token_id":"L1"}}`, true, true},
		{"operator transfer_nft to a stranger", operator, nft, transfer("L2", stranger), true, true},
		{"operator burn", operator, nft, `{"burn":{"token_id":"L2"}}`, true, true},
		{"operator transfer_nft to recovery", operator, nft, transfer("L2", recovery), false, true},
		{"transfer_nft with extra fields", spender, nft, fmt.Sprintf(`{"transfer_nft":{"recipient":%q,"token_id":"L1","extra":1}}`, stranger), true, false},
		{"transfer_nft next to another key", spender, nft, fmt.Sprintf(`{"other":{},"transfer_nft":{"recipient":%q,"token_id":"L1"}}`, stranger), true, false},
		{"unlisted owner transfer_nft", spender, nft, transfer("U1", stranger), false, true},
		{"unlisted owner burn", spender, nft, `{"burn":{"token_id":"U1"}}`, false, true},
		{"token that does not exist", spender, nft, transfer("none", stranger), false, false},
		{"token_id that is not a string", spender, nft, fmt.Sprintf(`{"transfer_nft":{"recipient":%q,"token_id":1}}`, stranger), false, false},
		{"cw20 burn on the cw721 contract", spender, nft, `{"burn":{"amount":"1"}}`, false, false},
		{"operator approve of a listed token", operator, nft, fmt.Sprintf(`{"approve":{"spender":%q,"token_id":"L1"}}`, stranger), false, true},
		{"transfer_nft on an address without contract", spender, noContract, transfer("L1", stranger), false, false},
	} {
		s.Run(tc.name, func() {
			execute := &wasmtypes.MsgExecuteContract{Sender: tc.sender.String(), Contract: tc.contract.String(), Msg: []byte(tc.body)}
			inner := authz.NewMsgExec(tc.sender, []sdk.Msg{execute})
			outer := authz.NewMsgExec(tc.sender, []sdk.Msg{&inner})
			locked := func(c sdk.Context) bool {
				return tc.denied && c.BlockHeight() == 2 && c.BlockTime().Equal(ctx.BlockTime())
			}

			// Ante: the execute itself and wrapped in two authz levels.
			for _, msg := range []sdk.Msg{execute, &outer} {
				for _, c := range []sdk.Context{ctx, before, expired} {
					err := s.policy(c, msg, nil, nil, nil)
					if locked(c) {
						s.Assert().ErrorIs(err, recoverylock.ErrLocked)
						s.Assert().ErrorContains(err, "of a token of a listed owner may only move it to the recovery address")
					} else {
						s.Assert().NoError(err)
					}
				}
			}

			// Internal dispatch: the guarded router, and the app's authz
			// keeper, which dispatches through it. Top-level dispatch: the
			// BaseApp router, which runs the messages of a transaction. Each
			// runs on a cache of the state, so the token stays where it is
			// for the next case.
			router := recoverylock.Router{Inner: s.App.MsgServiceRouter(), L: s.App.AppKeepers.RecoveryLock}
			authzKeeper := s.App.AppKeepers.AuthzKeeper
			for _, c := range []sdk.Context{ctx, before, expired} {
				rc, _ := c.CacheContext()
				_, routed := router.Handler(execute)(rc, execute)
				ac, _ := c.CacheContext()
				_, dispatched := authzKeeper.DispatchActions(ac, tc.sender, []sdk.Msg{execute})
				tc0, _ := c.CacheContext()
				_, topLevel := s.App.MsgServiceRouter().Handler(execute)(tc0, execute)
				for _, err := range []error{routed, dispatched, topLevel} {
					switch {
					case locked(c):
						s.Assert().ErrorIs(err, recoverylock.ErrLocked)
					case tc.valid:
						s.Assert().NoError(err)
					default:
						s.Assert().Error(err)
						s.Assert().NotErrorIs(err, recoverylock.ErrLocked)
					}
				}
			}

			// ibc-hooks: an ICS-20 packet whose memo calls the contract.
			hooks, ok := s.App.AppKeepers.HooksICS4Wrapper.Hooks.(ibchooks.OnRecvPacketOverrideHooks)
			s.Require().True(ok)
			data := types.FungibleTokenPacketData{
				Denom: "uatom", Amount: "1", Sender: "cosmos1qyqszqgpqyqszqgpqyqszqgpqyqszqgpjnp7du", Receiver: tc.contract.String(),
				Memo: fmt.Sprintf(`{"wasm":{"contract":%q,"msg":%s}}`, tc.contract.String(), tc.body),
			}
			raw, err := json.Marshal(data)
			s.Require().NoError(err)
			packet := ibcchannel.Packet{DestinationPort: types.PortID, DestinationChannel: "channel-0", Data: raw}
			for _, c := range []sdk.Context{ctx, before, expired} {
				app := &recvRecorder{}
				im := ibchooks.NewIBCMiddleware(app, &s.App.AppKeepers.HooksICS4Wrapper)
				ack := hooks.OnRecvPacketOverride(im, c, types.V1, packet, s.payer)
				s.Assert().False(ack.Success())
				// A refused packet never reaches the transfer app; any other
				// packet goes on to ibc-hooks as before.
				s.Assert().Equal(!locked(c), app.called)
			}
		})
	}

	// Gas: while active, the owner_of query is charged to the transaction's
	// gas meter, the same amount every time, and equal to the gas of the
	// same query on its own gas meter. A message without a cw721 move, and
	// any message before activation or after expiry, costs nothing.
	queryMeter := storetypes.NewGasMeter(recoverylock.CW721OwnerQueryGas)
	qctx := wasmtypes.WithTxContracts(ctx.WithGasMeter(queryMeter), wasmtypes.NewTxContracts())
	_, err = s.App.AppKeepers.WasmKeeper.QuerySmart(qctx, nft, []byte(`{"owner_of":{"token_id":"U1"}}`))
	s.Require().NoError(err)
	queryGas := queryMeter.GasConsumed()
	s.Require().Positive(queryGas)
	s.Require().Less(queryGas, uint64(recoverylock.CW721OwnerQueryGas))
	gasOf := func(c sdk.Context, body string) uint64 {
		c = c.WithGasMeter(storetypes.NewGasMeter(10_000_000))
		execute := &wasmtypes.MsgExecuteContract{Sender: spender.String(), Contract: nft.String(), Msg: []byte(body)}
		s.Require().NoError(s.policy(c, execute, nil, nil, nil))
		return c.GasMeter().GasConsumed()
	}
	unlistedMove := transfer("U1", stranger)
	s.Assert().Equal(queryGas, gasOf(ctx, unlistedMove))
	s.Assert().Equal(gasOf(ctx, unlistedMove), gasOf(ctx, unlistedMove))
	s.Assert().Zero(gasOf(ctx, fmt.Sprintf(`{"approve":{"spender":%q,"token_id":"U1"}}`, stranger)))
	s.Assert().Zero(gasOf(before, unlistedMove))
	s.Assert().Zero(gasOf(expired, unlistedMove))
}

// countingQuerier counts the owner_of queries the lock makes.
type countingQuerier struct {
	inner recoverylock.ContractQuerier
	calls int
}

func (q *countingQuerier) QuerySmart(ctx context.Context, contract sdk.AccAddress, req []byte) ([]byte, error) {
	q.calls++
	return q.inner.QuerySmart(ctx, contract, req)
}

// TestCW721QueryAfterFeeAndSignature runs signed transactions through the
// app's real ante handler while the lock is active, in CheckTx and in block
// execution, with the fee market off (SDK fee decorator) and on (Juno fee
// decorator). An approved spender's transfer_nft of a listed owner's token
// with a valid signature and a payable fee runs the owner_of query once and
// is refused. The same message with an invalid signature, or with a fee its
// payer cannot pay, is refused by the SDK decorators before the lock runs
// any query.
func (s *recoveryLockSuite) TestCW721QueryAfterFeeAndSignature() {
	before := s.Ctx // height 1, before activation
	gov := authtypes.NewModuleAddress(govtypes.ModuleName)
	ck := wasmkeeper.NewGovPermissionKeeper(s.App.AppKeepers.WasmKeeper)
	code, err := os.ReadFile("recoverylock/testdata/cw721_base_v0.16.0.wasm")
	s.Require().NoError(err)
	codeID, _, err := ck.Create(before, gov, code, &wasmtypes.AccessConfig{Permission: wasmtypes.AccessTypeEverybody})
	s.Require().NoError(err)
	nft, _, err := ck.Instantiate(before, codeID, gov, gov, []byte(fmt.Sprintf(`{"name":"N","symbol":"NFT","minter":%q}`, gov.String())), "nft", nil)
	s.Require().NoError(err)
	richKey, poorKey := secp256k1.GenPrivKey(), secp256k1.GenPrivKey()
	rich, poor := sdk.AccAddress(richKey.PubKey().Address()), sdk.AccAddress(poorKey.PubKey().Address())
	s.FundAcc(rich, sdk.NewCoins(sdk.NewInt64Coin("ujuno", 10_000_000)))
	s.FundAcc(poor, sdk.NewCoins(sdk.NewInt64Coin("ujuno", 1)))
	for _, setup := range []struct {
		sender sdk.AccAddress
		msg    string
	}{
		{gov, fmt.Sprintf(`{"mint":{"token_id":"L1","owner":%q}}`, s.listed.String())},
		{s.listed, fmt.Sprintf(`{"approve":{"spender":%q,"token_id":"L1"}}`, rich.String())},
		{s.listed, fmt.Sprintf(`{"approve_all":{"operator":%q}}`, poor.String())},
	} {
		_, err := ck.Execute(before, nft, setup.sender, []byte(setup.msg), nil)
		s.Require().NoError(err)
	}

	cfg := s.App.TxConfig()
	fee := sdk.NewCoins(sdk.NewInt64Coin("ujuno", 200_000))
	build := func(sender sdk.AccAddress, key cryptotypes.PrivKey) []byte {
		execute := &wasmtypes.MsgExecuteContract{
			Sender: sender.String(), Contract: nft.String(),
			Msg: []byte(fmt.Sprintf(`{"transfer_nft":{"recipient":%q,"token_id":"L1"}}`, s.other.String())),
		}
		b := cfg.NewTxBuilder()
		s.Require().NoError(b.SetMsgs(execute))
		b.SetGasLimit(1_500_000)
		b.SetFeeAmount(fee)
		return s.sign(b, key)
	}
	badSignature := func(raw []byte) []byte {
		decoded, err := cfg.TxDecoder()(raw)
		s.Require().NoError(err)
		b, err := cfg.WrapTxBuilder(decoded)
		s.Require().NoError(err)
		sigs, err := b.GetTx().GetSignaturesV2()
		s.Require().NoError(err)
		data, ok := sigs[0].Data.(*signing.SingleSignatureData)
		s.Require().True(ok)
		data.Signature = bytes.Clone(data.Signature)
		data.Signature[0] ^= 1
		s.Require().NoError(b.SetSignatures(sigs...))
		out, err := cfg.TxEncoder()(b.GetTx())
		s.Require().NoError(err)
		return out
	}
	valid := build(rich, richKey)
	cases := []struct {
		name    string
		raw     []byte
		want    error
		queries int
	}{
		{"valid signature and payable fee", valid, recoverylock.ErrLocked, 1},
		{"invalid signature", badSignature(valid), sdkerrors.ErrUnauthorized, 0},
		{"fee the payer cannot pay", build(poor, poorKey), sdkerrors.ErrInsufficientFunds, 0},
	}

	lock := s.App.AppKeepers.RecoveryLock
	counter := &countingQuerier{inner: &s.App.AppKeepers.WasmKeeper}
	lock.SetContractQuerier(counter)
	defer lock.SetContractQuerier(&s.App.AppKeepers.WasmKeeper)
	run := func(market string) {
		for _, tc := range cases {
			decoded, err := cfg.TxDecoder()(tc.raw)
			s.Require().NoError(err)
			for _, checkTx := range []bool{true, false} {
				s.Run(fmt.Sprintf("%s, fee market %s, CheckTx %t", tc.name, market, checkTx), func() {
					counter.calls = 0
					c, _ := s.Ctx.WithBlockHeight(2).WithIsCheckTx(checkTx).CacheContext()
					_, err := s.App.AnteHandler()(c, decoded, false)
					s.Require().ErrorIs(err, tc.want)
					s.Require().Equal(tc.queries, counter.calls)
					if errors.Is(tc.want, recoverylock.ErrLocked) {
						s.Require().ErrorContains(err, "cw721 transfer_nft of a token of a listed owner may only move it to the recovery address")
					}
				})
			}
		}
	}
	market := s.App.AppKeepers.FeeMarketKeeper
	params, err := market.GetParams(s.Ctx)
	s.Require().NoError(err)
	params.Enabled = false
	s.Require().NoError(market.SetParams(s.Ctx, params))
	run("off")
	s.enableFeeMarket()
	run("on")
}

// TestCW721OwnerChangeInTx runs signed transactions in blocks while the lock
// is active. The first message of each moves an unlisted owner's token into
// the listed wallet; the second, signed by an operator the listed wallet
// approved for all its tokens before activation, moves the token on. The
// ante handler sees the unlisted owner for both messages. A move to a
// stranger is refused when the second message runs and the whole
// transaction fails; a move to the recovery address is included.
func (s *recoveryLockSuite) TestCW721OwnerChangeInTx() {
	before := s.Ctx // height 1, before activation
	gov := authtypes.NewModuleAddress(govtypes.ModuleName)
	ck := wasmkeeper.NewGovPermissionKeeper(s.App.AppKeepers.WasmKeeper)
	code, err := os.ReadFile("recoverylock/testdata/cw721_base_v0.16.0.wasm")
	s.Require().NoError(err)
	codeID, _, err := ck.Create(before, gov, code, &wasmtypes.AccessConfig{Permission: wasmtypes.AccessTypeEverybody})
	s.Require().NoError(err)
	nft, _, err := ck.Instantiate(before, codeID, gov, gov, []byte(fmt.Sprintf(`{"name":"N","symbol":"NFT","minter":%q}`, gov.String())), "nft", nil)
	s.Require().NoError(err)
	ownerKey, operatorKey := secp256k1.GenPrivKey(), secp256k1.GenPrivKey()
	owner, operator := sdk.AccAddress(ownerKey.PubKey().Address()), sdk.AccAddress(operatorKey.PubKey().Address())
	for _, addr := range []sdk.AccAddress{owner, operator} {
		s.FundAcc(addr, sdk.NewCoins(sdk.NewInt64Coin("ujuno", 10_000_000)))
	}
	for _, setup := range []struct {
		sender sdk.AccAddress
		msg    string
	}{
		{gov, fmt.Sprintf(`{"mint":{"token_id":"T1","owner":%q}}`, owner.String())},
		{gov, fmt.Sprintf(`{"mint":{"token_id":"T2","owner":%q}}`, owner.String())},
		{gov, fmt.Sprintf(`{"mint":{"token_id":"T3","owner":%q}}`, owner.String())},
		{s.listed, fmt.Sprintf(`{"approve_all":{"operator":%q}}`, operator.String())},
	} {
		_, err := ck.Execute(before, nft, setup.sender, []byte(setup.msg), nil)
		s.Require().NoError(err)
	}
	s.enableFeeMarket()
	s.Commit()

	transfer := func(sender sdk.AccAddress, token string, to sdk.AccAddress) *wasmtypes.MsgExecuteContract {
		return &wasmtypes.MsgExecuteContract{
			Sender: sender.String(), Contract: nft.String(),
			Msg: []byte(fmt.Sprintf(`{"transfer_nft":{"recipient":%q,"token_id":%q}}`, to.String(), token)),
		}
	}
	ownerOf := func(token string) string {
		ctx := s.App.NewUncachedContext(false, s.Ctx.BlockHeader())
		res, err := s.App.AppKeepers.WasmKeeper.QuerySmart(ctx, nft, []byte(fmt.Sprintf(`{"owner_of":{"token_id":%q}}`, token)))
		s.Require().NoError(err)
		var out struct {
			Owner string `json:"owner"`
		}
		s.Require().NoError(json.Unmarshal(res, &out))
		return out.Owner
	}
	deliver := func(token string, to sdk.AccAddress) *abci.ExecTxResult {
		b := s.App.TxConfig().NewTxBuilder()
		s.Require().NoError(b.SetMsgs(transfer(owner, token, s.listed), transfer(operator, token, to)))
		b.SetGasLimit(3_000_000)
		b.SetFeeAmount(sdk.NewCoins(sdk.NewInt64Coin("ujuno", 300_000)))
		raw := s.sign(b, ownerKey, operatorKey)
		results, err := s.App.FinalizeBlock(&abci.RequestFinalizeBlock{
			Height: s.Ctx.BlockHeight(), Time: s.Ctx.BlockTime(), Txs: [][]byte{raw},
		})
		s.Require().NoError(err)
		s.Require().Len(results.TxResults, 1)
		_, err = s.App.Commit()
		s.Require().NoError(err)
		ctx := s.App.NewUncachedContext(false, s.Ctx.BlockHeader())
		s.Ctx = ctx.WithBlockHeight(ctx.BlockHeight() + 1).WithBlockTime(ctx.BlockTime().Add(time.Second))
		return results.TxResults[0]
	}

	refused := deliver("T1", s.other)
	s.Require().Equal("recoverylock", refused.Codespace, refused.Log)
	s.Require().Contains(refused.Log, "message index: 1")
	s.Require().Contains(refused.Log, "cw721 transfer_nft of a token of a listed owner may only move it to the recovery address")
	s.Require().Equal(owner.String(), ownerOf("T1"))

	included := deliver("T2", s.recovery)
	s.Require().Zero(included.Code, included.Log)
	s.Require().Equal(s.recovery.String(), ownerOf("T2"))

	// One owner_of query per execute on every route: the guarded router,
	// the authz keeper, which dispatches through it, and the BaseApp router.
	lock := s.App.AppKeepers.RecoveryLock
	counter := &countingQuerier{inner: &s.App.AppKeepers.WasmKeeper}
	lock.SetContractQuerier(counter)
	defer lock.SetContractQuerier(&s.App.AppKeepers.WasmKeeper)
	move := transfer(owner, "T3", s.other)
	router := recoverylock.Router{Inner: s.App.MsgServiceRouter(), L: lock}
	routes := map[string]func(sdk.Context) error{
		"guarded router": func(c sdk.Context) error { _, err := router.Handler(move)(c, move); return err },
		"authz keeper": func(c sdk.Context) error {
			_, err := s.App.AppKeepers.AuthzKeeper.DispatchActions(c, owner, []sdk.Msg{move})
			return err
		},
		"BaseApp router": func(c sdk.Context) error { _, err := s.App.MsgServiceRouter().Handler(move)(c, move); return err },
	}
	for name, run := range routes {
		s.Run(name, func() {
			counter.calls = 0
			c, _ := s.Ctx.CacheContext()
			s.Require().NoError(run(c))
			s.Require().Equal(1, counter.calls)
		})
	}
}

func newAddr() sdk.AccAddress { return sdk.AccAddress(secp256k1.GenPrivKey().PubKey().Address()) }

func (s *recoveryLockSuite) TestSignedRecovery() {
	bank := s.App.AppKeepers.BankKeeper
	account := s.App.AppKeepers.AccountKeeper
	funded := sdk.NewCoins(sdk.NewInt64Coin("ujuno", 1000000))
	for _, addr := range []sdk.AccAddress{s.listed, s.payer} {
		s.FundAcc(addr, funded)
	}
	s.enableFeeMarket()
	s.Commit()

	fee := sdk.NewCoins(sdk.NewInt64Coin("ujuno", 50000))
	amount := sdk.NewCoins(sdk.NewInt64Coin("ujuno", 1000))
	msg := &banktypes.MsgSend{FromAddress: s.listed.String(), ToAddress: s.other.String(), Amount: amount}
	denied := s.signed(msg, s.payer, fee, s.TestPrivKeys[0], s.TestPrivKeys[1])
	msg.ToAddress = s.recovery.String()
	missingPayerSignature := s.signed(msg, s.payer, fee, s.TestPrivKeys[0])
	allowed := s.signed(msg, s.payer, fee, s.TestPrivKeys[0], s.TestPrivKeys[1])
	results, err := s.App.FinalizeBlock(&abci.RequestFinalizeBlock{
		Height: s.Ctx.BlockHeight(), Time: s.Ctx.BlockTime(), Txs: [][]byte{denied, missingPayerSignature, allowed},
	})
	s.Require().NoError(err)
	s.Require().Len(results.TxResults, 3)
	s.Require().Equal("recoverylock", results.TxResults[0].Codespace, results.TxResults[0].Log)
	s.Require().NotZero(results.TxResults[1].Code, results.TxResults[1].Log)
	s.Require().Zero(results.TxResults[2].Code, results.TxResults[2].Log)
	foundFeePayer := false
	for _, event := range results.TxResults[2].Events {
		if event.Type == sdk.EventTypeTx {
			for _, attr := range event.Attributes {
				if attr.Key == sdk.AttributeKeyFeePayer && attr.Value == s.payer.String() {
					foundFeePayer = true
				}
			}
		}
	}
	s.Require().True(foundFeePayer)
	_, err = s.App.Commit()
	s.Require().NoError(err)
	ctx := s.App.NewUncachedContext(false, s.Ctx.BlockHeader())
	s.Require().Equal(funded.Sub(amount...), bank.GetAllBalances(ctx, s.listed))
	s.Require().Equal(funded.Sub(fee...), bank.GetAllBalances(ctx, s.payer))
	s.Require().Equal(amount, bank.GetAllBalances(ctx, s.recovery))
	s.Require().Empty(bank.GetAllBalances(ctx, s.other))
	s.Require().Equal(uint64(1), account.GetAccount(ctx, s.listed).GetSequence())
	s.Require().Equal(uint64(1), account.GetAccount(ctx, s.payer).GetSequence())

	s.Ctx = ctx.WithBlockHeight(ctx.BlockHeight() + 1).WithBlockTime(ctx.BlockTime().Add(time.Second))
	msg.Amount = funded
	insufficientFunds := s.signed(msg, s.payer, fee, s.TestPrivKeys[0], s.TestPrivKeys[1])
	results, err = s.App.FinalizeBlock(&abci.RequestFinalizeBlock{
		Height: s.Ctx.BlockHeight(), Time: s.Ctx.BlockTime(), Txs: [][]byte{insufficientFunds},
	})
	s.Require().NoError(err)
	s.Require().Len(results.TxResults, 1)
	s.Require().NotZero(results.TxResults[0].Code)
	s.Require().Contains(results.TxResults[0].Log, "insufficient funds")
	_, err = s.App.Commit()
	s.Require().NoError(err)
	ctx = s.App.NewUncachedContext(false, s.Ctx.BlockHeader())
	s.Require().Equal(funded.Sub(amount...), bank.GetAllBalances(ctx, s.listed))
	s.Require().Equal(funded.Sub(fee...).Sub(fee...), bank.GetAllBalances(ctx, s.payer))
	s.Require().Equal(amount, bank.GetAllBalances(ctx, s.recovery))
	s.Require().Equal(uint64(2), account.GetAccount(ctx, s.listed).GetSequence())
	s.Require().Equal(uint64(2), account.GetAccount(ctx, s.payer).GetSequence())
}

func (s *recoveryLockSuite) TestBankSourcesAndStakingHooks() {
	ctx := s.Ctx.WithBlockHeight(2)
	k := s.App.AppKeepers
	amount := sdk.NewInt64Coin("ujuno", 1000)
	coins := sdk.NewCoins(amount)
	s.FundAcc(s.listed, coins)
	s.Require().ErrorIs(k.BankKeeper.SendCoins(ctx, s.listed, s.other, coins), recoverylock.ErrLocked)
	s.Require().NoError(k.BankKeeper.SendCoins(ctx, s.listed, s.recovery, coins))
	s.Require().NoError(k.BankKeeper.SendCoins(ctx, s.recovery, s.listed, coins))
	s.Require().Equal(coins, k.BankKeeper.GetAllBalances(ctx, s.listed))
	s.Require().Empty(k.BankKeeper.GetAllBalances(ctx, s.other))

	vals, err := k.StakingKeeper.GetBondedValidatorsByPower(ctx)
	s.Require().NoError(err)
	s.Require().NotEmpty(vals)
	val := vals[0]
	validator, err := k.StakingKeeper.ValidatorAddressCodec().StringToBytes(val.OperatorAddress)
	s.Require().NoError(err)
	_, err = k.StakingKeeper.Delegate(ctx, s.listed, amount.Amount, stakingtypes.Unbonded, val, true)
	s.Require().ErrorIs(err, recoverylock.ErrLocked)
	s.Require().Equal(coins, k.BankKeeper.GetAllBalances(ctx, s.listed))

	s.Require().NoError(k.DistrKeeper.SetDelegatorWithdrawAddr(ctx, s.listed, s.other))
	s.Require().NoError(k.DistrKeeper.SetDelegatorWithdrawAddr(ctx, s.recovery, s.other))
	hooks := k.StakingKeeper.Hooks()
	s.Require().NoError(hooks.BeforeDelegationRemoved(ctx, s.listed, validator))
	s.Require().NoError(hooks.BeforeDelegationRemoved(ctx, s.recovery, validator))
	listedReceiver, err := k.DistrKeeper.GetDelegatorWithdrawAddr(ctx, s.listed)
	s.Require().NoError(err)
	s.Require().Equal(s.listed, listedReceiver)
	unlistedReceiver, err := k.DistrKeeper.GetDelegatorWithdrawAddr(ctx, s.recovery)
	s.Require().NoError(err)
	s.Require().Equal(s.other, unlistedReceiver)
}

func (s *recoveryLockSuite) TestExternalDenomAdmin() {
	ctx := s.Ctx.WithBlockHeight(2)
	k := s.App.AppKeepers
	params := k.TokenFactoryKeeper.GetParams(ctx)
	params.DenomCreationFee = sdk.NewCoins(sdk.NewInt64Coin("ujuno", 10_000_000))
	s.Require().NoError(k.TokenFactoryKeeper.SetParams(ctx, params))
	s.FundAcc(s.other, params.DenomCreationFee)
	server := tokenfactorykeeper.NewMsgServerImpl(k.TokenFactoryKeeper)
	denom, err := server.CreateDenom(ctx, &tokenfactorytypes.MsgCreateDenom{Sender: s.other.String(), Subdenom: "recovery-test"})
	s.Require().NoError(err)
	coin := sdk.NewInt64Coin(denom.NewTokenDenom, 3)
	_, err = server.Mint(ctx, &tokenfactorytypes.MsgMint{
		Sender: s.other.String(), MintToAddress: s.listed.String(), Amount: coin,
	})
	s.Require().NoError(err)
	_, err = server.Burn(ctx, &tokenfactorytypes.MsgBurn{
		Sender: s.other.String(), BurnFromAddress: s.listed.String(), Amount: coin,
	})
	s.Require().ErrorIs(err, recoverylock.ErrLocked)
	force := &tokenfactorytypes.MsgForceTransfer{
		Sender: s.other.String(), TransferFromAddress: s.listed.String(), TransferToAddress: s.other.String(), Amount: coin,
	}
	_, err = server.ForceTransfer(ctx, force)
	s.Require().ErrorIs(err, recoverylock.ErrLocked)
	s.Require().Equal(coin, k.BankKeeper.GetBalance(ctx, s.listed, coin.Denom))
	s.Require().Equal(coin, k.BankKeeper.GetSupply(ctx, coin.Denom))
	force.TransferToAddress = s.recovery.String()
	_, err = server.ForceTransfer(ctx, force)
	s.Require().NoError(err)
	s.Require().Equal(coin, k.BankKeeper.GetBalance(ctx, s.recovery, coin.Denom))
}

func (s *recoveryLockSuite) TestFeeBypassesAndPayout() {
	k := s.App.AppKeepers
	s.enableFeeMarket()
	funded := sdk.NewCoins(sdk.NewInt64Coin("ujuno", 1_000_000))
	s.FundAcc(s.listed, funded)
	s.FundAcc(s.payer, funded)
	s.FundModuleAcc(feepaytypes.ModuleName, funded)

	contract := s.other.String()
	fp := k.FeePayKeeper.GetParams(s.Ctx)
	fp.EnableFeepay = true
	s.Require().NoError(k.FeePayKeeper.SetParams(s.Ctx, fp))
	k.FeePayKeeper.SetFeePayContract(s.Ctx, feepaytypes.FeePayContract{
		ContractAddress: contract, Balance: 1_000_000, WalletLimit: 10,
	})
	fs := k.FeeShareKeeper.GetParams(s.Ctx)
	fs.EnableFeeShare = true
	s.Require().NoError(k.FeeShareKeeper.SetParams(s.Ctx, fs))
	k.FeeShareKeeper.SetFeeShare(s.Ctx, feesharetypes.FeeShare{
		ContractAddress: contract, DeployerAddress: contract, WithdrawerAddress: contract,
	})
	s.Commit()

	allowedBody := fmt.Sprintf(`{"transfer":{"recipient":%q,"amount":"1"}}`, s.recovery.String())
	execute := &wasmtypes.MsgExecuteContract{
		Sender: s.listed.String(), Contract: contract, Msg: []byte(allowedBody),
	}
	zeroFee := s.signed(execute, s.payer, nil, s.TestPrivKeys[0], s.TestPrivKeys[1])
	execute.Msg = []byte(`{"forbidden":{}}`)
	fee := sdk.NewCoins(sdk.NewInt64Coin("ujuno", 50000))
	unsafe := s.signed(execute, s.payer, fee, s.TestPrivKeys[0], s.TestPrivKeys[1])

	relay := &types.MsgTransfer{
		Sender: s.listed.String(), Receiver: s.other.String(), SourcePort: "transfer",
		SourceChannel: "channel-0", Token: fee[0], TimeoutTimestamp: uint64(s.Ctx.BlockTime().Add(time.Hour).UnixNano()),
	}
	relayerBypass := s.signed(relay, nil, nil, s.TestPrivKeys[0])

	results, err := s.App.FinalizeBlock(&abci.RequestFinalizeBlock{
		Height: s.Ctx.BlockHeight(), Time: s.Ctx.BlockTime(), Txs: [][]byte{zeroFee, unsafe, relayerBypass},
	})
	s.Require().NoError(err)
	s.Require().Len(results.TxResults, 3)
	for _, result := range results.TxResults {
		s.Require().Equal("recoverylock", result.Codespace, result.Log)
		for _, event := range result.Events {
			s.Require().NotEqual(feesharetypes.EventTypePayoutFeeShare, event.Type)
		}
	}
	_, err = s.App.Commit()
	s.Require().NoError(err)
	ctx := s.App.NewUncachedContext(false, s.Ctx.BlockHeader())
	fpc, err := k.FeePayKeeper.GetContract(ctx, contract)
	s.Require().NoError(err)
	s.Require().Equal(uint64(1_000_000), fpc.Balance)
	s.Require().Equal(funded, k.BankKeeper.GetAllBalances(ctx, s.payer))
	s.Require().Equal(funded, k.BankKeeper.GetAllBalances(ctx, s.listed))
	s.Require().Empty(k.BankKeeper.GetAllBalances(ctx, s.other))
	s.Require().Empty(k.BankKeeper.GetAllBalances(ctx, k.AccountKeeper.GetModuleAddress(feemarkettypes.FeeCollectorName)))
}

func (s *recoveryLockSuite) TestExistingAuthzGrant() {
	ctx := s.Ctx.WithBlockHeight(2)
	k := s.App.AppKeepers
	coins := sdk.NewCoins(sdk.NewInt64Coin("ujuno", 1000))
	s.FundAcc(s.listed, coins)
	send := &banktypes.MsgSend{FromAddress: s.listed.String(), ToAddress: s.recovery.String(), Amount: coins}
	authorization := authz.NewGenericAuthorization(sdk.MsgTypeURL(send))
	s.Require().NoError(k.AuthzKeeper.SaveGrant(s.Ctx, s.other, s.listed, authorization, nil))
	_, err := k.AuthzKeeper.DispatchActions(ctx, s.other, []sdk.Msg{send})
	s.Require().ErrorIs(err, recoverylock.ErrLocked)
	s.Require().Equal(coins, k.BankKeeper.GetAllBalances(ctx, s.listed))
	s.Require().Empty(k.BankKeeper.GetAllBalances(ctx, s.recovery))

	s.FundAcc(s.payer, coins)
	send.FromAddress = s.payer.String()
	s.Require().NoError(k.AuthzKeeper.SaveGrant(s.Ctx, s.other, s.payer, authorization, nil))
	_, err = k.AuthzKeeper.DispatchActions(ctx, s.other, []sdk.Msg{send})
	s.Require().NoError(err)
	s.Require().Equal(coins, k.BankKeeper.GetAllBalances(ctx, s.recovery))
}

func (s *recoveryLockSuite) TestUnbondingSlots() {
	k := s.App.AppKeepers.StakingKeeper
	params, err := k.GetParams(s.Ctx)
	s.Require().NoError(err)
	params.UnbondingTime = 28 * 24 * time.Hour
	params.MaxEntries = 7
	s.Require().NoError(k.SetParams(s.Ctx, params))

	vals, err := k.GetBondedValidatorsByPower(s.Ctx)
	s.Require().NoError(err)
	s.Require().NotEmpty(vals)
	val := vals[0]
	validator, err := k.ValidatorAddressCodec().StringToBytes(val.OperatorAddress)
	s.Require().NoError(err)
	unit := sdk.NewInt64Coin(params.BondDenom, 1)
	s.FundAcc(s.listed, sdk.NewCoins(sdk.NewInt64Coin(params.BondDenom, 100)))
	_, err = k.Delegate(s.Ctx, s.listed, math.NewInt(100), stakingtypes.Unbonded, val, true)
	s.Require().NoError(err)
	val, err = k.GetValidator(s.Ctx, validator)
	s.Require().NoError(err)
	rewards := sdk.NewCoins(sdk.NewInt64Coin("ujuno", 20_000_000))
	s.FundModuleAcc(distrtypes.ModuleName, rewards)
	distribution := s.App.AppKeepers.DistrKeeper
	s.Require().NoError(distribution.SetDelegatorWithdrawAddr(s.Ctx, s.listed, s.other))
	s.Require().NoError(distribution.AllocateTokensToValidator(s.Ctx, val, sdk.NewDecCoinsFromCoins(rewards...)))
	server := stakingkeeper.NewMsgServerImpl(k)
	undelegate := &stakingtypes.MsgUndelegate{DelegatorAddress: s.listed.String(), ValidatorAddress: val.OperatorAddress, Amount: unit}
	for i := range params.MaxEntries {
		ctx := s.Ctx.WithBlockHeight(int64(i) + 2)
		_, err := server.Undelegate(ctx, undelegate)
		s.Require().NoError(err)
	}

	ctx := s.Ctx.WithBlockHeight(9)
	bank := s.App.AppKeepers.BankKeeper
	s.Require().True(bank.GetBalance(ctx, s.listed, "ujuno").IsPositive())
	s.Require().Empty(bank.GetAllBalances(ctx, s.other))
	fee := sdk.NewCoins(sdk.NewInt64Coin("ujuno", 50000))
	s.Require().NoError(s.policy(ctx, undelegate, s.payer, nil, fee))
	_, err = server.Undelegate(ctx, undelegate)
	s.Require().ErrorIs(err, stakingtypes.ErrMaxUnbondingDelegationEntries)
	cancel := &stakingtypes.MsgCancelUnbondingDelegation{
		DelegatorAddress: s.listed.String(), ValidatorAddress: val.OperatorAddress, Amount: unit, CreationHeight: 2,
	}
	s.Require().NoError(s.policy(ctx, cancel, s.payer, nil, fee))
	_, err = server.CancelUnbondingDelegation(ctx, cancel)
	s.Require().NoError(err)
	_, err = server.Undelegate(ctx, undelegate)
	s.Require().NoError(err)

	ctx = ctx.WithBlockTime(ctx.BlockTime().Add(params.UnbondingTime))
	_, err = k.CompleteUnbonding(ctx, s.listed, validator)
	s.Require().NoError(err)
	s.Require().Equal(sdk.NewInt64Coin(params.BondDenom, 7), s.App.AppKeepers.BankKeeper.GetBalance(ctx, s.listed, params.BondDenom))
}

func (s *recoveryLockSuite) TestUnlistedAnteParity() {
	k := s.App.AppKeepers
	s.enableFeeMarket()
	s.FundAcc(s.payer, sdk.NewCoins(sdk.NewInt64Coin("ujuno", 1_000_000)))
	msg := &banktypes.MsgSend{FromAddress: s.payer.String(), ToAddress: s.listed.String(), Amount: sdk.NewCoins(sdk.NewInt64Coin("ujuno", 500))}
	fee := sdk.NewCoins(sdk.NewInt64Coin("ujuno", 50000))
	raw := s.signed(msg, nil, fee, s.TestPrivKeys[1])
	decoded, err := s.App.TxConfig().TxDecoder()(raw)
	s.Require().NoError(err)
	ctx := s.Ctx.WithBlockHeight(2)

	check := func() (sdk.Events, uint64, sdk.Coins) {
		cached, _ := ctx.CacheContext()
		out, err := s.App.AnteHandler()(cached, decoded, false)
		s.Require().NoError(err)
		return out.EventManager().Events(), out.GasMeter().GasConsumed(), k.BankKeeper.GetAllBalances(out, s.payer)
	}
	activeEvents, activeGas, activeBalance := check()
	k.RecoveryLock.Cfg = nil
	events, gas, balance := check()
	s.Require().Equal(events, activeEvents)
	s.Require().Equal(gas, activeGas)
	s.Require().Equal(balance, activeBalance)
}

func (s *recoveryLockSuite) TestICAHostAndGovernanceDispatch() {
	ctx := s.Ctx.WithBlockHeight(2)
	k := s.App.AppKeepers
	coins := sdk.NewCoins(sdk.NewInt64Coin("ujuno", 1000))
	s.FundAcc(s.listed, coins)
	s.FundAcc(s.payer, coins)
	ica := sdk.AccAddress(bytes.Repeat([]byte{0x42}, 32))
	send := &banktypes.MsgSend{FromAddress: s.listed.String(), ToAddress: s.recovery.String(), Amount: coins}
	auth := authz.NewGenericAuthorization(sdk.MsgTypeURL(send))
	s.Require().NoError(k.AuthzKeeper.SaveGrant(s.Ctx, ica, s.listed, auth, nil))
	s.Require().NoError(k.AuthzKeeper.SaveGrant(s.Ctx, ica, s.payer, auth, nil))

	const (
		sourcePort  = "icacontroller-test"
		destPort    = "icahost"
		destChannel = "channel-0"
		connection  = "connection-0"
	)
	metadata := icatypes.NewMetadata(icatypes.Version, connection, connection, ica.String(), icatypes.EncodingProtobuf, icatypes.TxTypeSDKMultiMsg)
	k.IBCKeeper.ChannelKeeper.SetChannel(ctx, destPort, destChannel, ibcchannel.Channel{
		State: ibcchannel.OPEN, Ordering: ibcchannel.ORDERED,
		ConnectionHops: []string{connection}, Version: string(icatypes.ModuleCdc.MustMarshalJSON(&metadata)),
	})
	host := k.ICAHostKeeper
	host.SetInterchainAccountAddress(ctx, connection, sourcePort, ica.String())
	params := host.GetParams(ctx)
	params.AllowMessages = []string{"*"}
	host.SetParams(ctx, params)

	callHost := func(msg sdk.Msg) error {
		data, err := icatypes.SerializeCosmosTx(s.App.AppCodec(), []proto.Message{msg}, icatypes.EncodingProtobuf)
		s.Require().NoError(err)
		payload := icatypes.InterchainAccountPacketData{Type: icatypes.EXECUTE_TX, Data: data}
		_, err = host.OnRecvPacket(ctx, ibcchannel.Packet{
			Data: payload.GetBytes(), SourcePort: sourcePort, DestinationPort: destPort, DestinationChannel: destChannel,
		})
		return err
	}
	exec := authz.NewMsgExec(ica, []sdk.Msg{send})
	s.Require().ErrorIs(callHost(&exec), recoverylock.ErrLocked)
	host.SetInterchainAccountAddress(ctx, connection, sourcePort, s.listed.String())
	s.Require().ErrorIs(callHost(send), recoverylock.ErrLocked)
	host.SetInterchainAccountAddress(ctx, connection, sourcePort, ica.String())
	_, err := k.GovKeeper.Router().Handler(send)(ctx, send)
	s.Require().ErrorIs(err, recoverylock.ErrLocked)
	s.Require().Equal(coins, k.BankKeeper.GetAllBalances(ctx, s.listed))
	s.Require().Empty(k.BankKeeper.GetAllBalances(ctx, s.recovery))
	send.FromAddress = s.payer.String()
	exec = authz.NewMsgExec(ica, []sdk.Msg{send})
	s.Require().NoError(callHost(&exec))
	s.Require().Equal(coins, k.BankKeeper.GetAllBalances(ctx, s.recovery))
}

func (s *recoveryLockSuite) TestCommissionOnValidatorRemoval() {
	ctx := s.Ctx.WithBlockHeight(2)
	k := s.App.AppKeepers
	val := sdk.ValAddress(s.listed)
	amount := sdk.NewCoins(sdk.NewInt64Coin("ujuno", 1000))
	reward := sdk.NewDecCoinsFromCoins(amount...)
	s.FundModuleAcc(distrtypes.ModuleName, amount)
	s.Require().NoError(k.DistrKeeper.SetValidatorOutstandingRewards(ctx, val, distrtypes.ValidatorOutstandingRewards{Rewards: reward}))
	s.Require().NoError(k.DistrKeeper.SetValidatorAccumulatedCommission(ctx, val, distrtypes.ValidatorAccumulatedCommission{Commission: reward}))
	s.Require().NoError(k.DistrKeeper.SetDelegatorWithdrawAddr(ctx, s.listed, s.other))
	s.Require().NoError(k.StakingKeeper.Hooks().AfterValidatorRemoved(ctx, sdk.ConsAddress(s.other), val))
	s.Require().Equal(amount, k.BankKeeper.GetAllBalances(ctx, s.listed))
	s.Require().Empty(k.BankKeeper.GetAllBalances(ctx, s.other))
	withdraw, err := k.DistrKeeper.GetDelegatorWithdrawAddr(ctx, s.listed)
	s.Require().NoError(err)
	s.Require().Equal(s.listed, withdraw)
}

func (s *recoveryLockSuite) TestIBCEscrowAndRefunds() {
	ctx := s.Ctx.WithBlockHeight(2)
	k := s.App.AppKeepers
	const port, localChannel, remoteChannel = types.PortID, "channel-0", "channel-1"
	coin := sdk.NewInt64Coin("ujuno", 1_000)
	escrowAddress := types.GetEscrowAddress(port, localChannel)
	s.FundAcc(s.listed, sdk.NewCoins(sdk.NewInt64Coin(coin.Denom, 3_000)))
	for range 3 {
		s.Require().NoError(k.TransferKeeper.EscrowCoin(s.Ctx, s.listed, escrowAddress, coin))
	}
	s.FundAcc(s.listed, sdk.NewCoins(coin))
	s.Require().ErrorIs(k.TransferKeeper.EscrowCoin(ctx, s.listed, escrowAddress, coin), recoverylock.ErrLocked)
	s.Require().Equal(coin, k.BankKeeper.GetBalance(ctx, s.listed, coin.Denom))

	data := types.NewInternalTransferRepresentation(
		types.Token{Denom: types.NewDenom(coin.Denom), Amount: coin.Amount.String()},
		s.listed.String(), s.other.String(), "",
	)
	s.Require().NoError(k.TransferKeeper.OnTimeoutPacket(ctx, port, localChannel, data))
	ack := ibcchannel.NewErrorAcknowledgement(errTestAcknowledgement)
	s.Require().NoError(k.TransferKeeper.OnAcknowledgementPacket(ctx, port, localChannel, data, ack))
	data.Token.Denom = types.NewDenom(coin.Denom, types.NewHop(port, remoteChannel))
	data.Sender, data.Receiver = data.Receiver, data.Sender
	s.Require().NoError(k.TransferKeeper.OnRecvPacket(ctx, data, port, remoteChannel, port, localChannel))
	s.Require().Equal(sdk.NewInt64Coin(coin.Denom, 4_000), k.BankKeeper.GetBalance(ctx, s.listed, coin.Denom))
	s.Require().Empty(k.BankKeeper.GetAllBalances(ctx, escrowAddress))
}

func (s *recoveryLockSuite) TestEscrowedGovernanceDeposits() {
	ctx := s.Ctx.WithBlockHeight(2)
	k := s.App.AppKeepers
	coin := sdk.NewInt64Coin("ujuno", 1_000)
	amount := sdk.NewCoins(coin)
	s.FundModuleAcc("gov", amount.Add(coin))
	for _, id := range []uint64{10, 11} {
		s.Require().NoError(k.GovKeeper.SetDeposit(s.Ctx, govv1.Deposit{
			ProposalId: id, Depositor: s.listed.String(), Amount: amount,
		}))
	}
	before := k.BankKeeper.GetSupply(ctx, coin.Denom)
	s.Require().NoError(k.GovKeeper.RefundAndDeleteDeposits(ctx, 10))
	s.Require().NoError(k.GovKeeper.DeleteAndBurnDeposits(ctx, 11))
	s.Require().Equal(coin, k.BankKeeper.GetBalance(ctx, s.listed, coin.Denom))
	s.Require().Equal(before.Sub(coin), k.BankKeeper.GetSupply(ctx, coin.Denom))
}

func (s *recoveryLockSuite) TestNestedAuthzDecodeBounds() {
	unlisted := &banktypes.MsgSend{
		FromAddress: s.payer.String(), ToAddress: s.other.String(),
		Amount: sdk.NewCoins(sdk.NewInt64Coin("ujuno", 100)),
	}
	wrap := func(msg sdk.Msg, depth int) sdk.Msg {
		for range depth {
			exec := authz.NewMsgExec(s.other, []sdk.Msg{msg})
			msg = &exec
		}
		return msg
	}
	ctx := s.Ctx.WithBlockHeight(2)
	s.Require().NoError(s.policy(ctx, wrap(unlisted, 7), nil, nil, nil))

	deep := wrap(unlisted, codectypes.MaxUnpackAnyRecursionDepth+4)
	b := s.App.TxConfig().NewTxBuilder()
	s.Require().NoError(b.SetMsgs(deep))
	b.SetGasLimit(200_000)
	raw, err := s.App.TxConfig().TxEncoder()(b.GetTx())
	s.Require().NoError(err)
	_, err = s.App.TxConfig().TxDecoder()(raw)
	s.Require().ErrorContains(err, "max depth")

	packet, err := icatypes.SerializeCosmosTx(s.App.AppCodec(), []proto.Message{deep}, icatypes.EncodingProtobuf)
	s.Require().NoError(err)
	_, err = icatypes.DeserializeCosmosTx(s.App.AppCodec(), packet, icatypes.EncodingProtobuf)
	s.Require().ErrorContains(err, "max depth")
}

func (s *recoveryLockSuite) TestUnlistedRelayerBypassParity() {
	s.enableFeeMarket()
	s.FundAcc(s.payer, sdk.NewCoins(sdk.NewInt64Coin("ujuno", 1_000_000)))
	msg := &types.MsgTransfer{
		Sender: s.payer.String(), Receiver: s.other.String(), SourcePort: "transfer",
		SourceChannel: "channel-0", Token: sdk.NewInt64Coin("ujuno", 500),
		TimeoutTimestamp: uint64(s.Ctx.BlockTime().Add(time.Hour).UnixNano()),
	}
	b := s.App.TxConfig().NewTxBuilder()
	s.Require().NoError(b.SetMsgs(msg))
	b.SetGasLimit(200_000)
	b.GetTx().(interface{ GetProtoTx() *txtypes.Tx }).GetProtoTx().AuthInfo.Fee.Granter = "unused"
	raw := s.sign(b, s.TestPrivKeys[1])
	decoded, err := s.App.TxConfig().TxDecoder()(raw)
	s.Require().NoError(err)
	ctx := s.Ctx.WithBlockHeight(2)
	active, _ := ctx.CacheContext()
	_, err = s.App.AnteHandler()(active, decoded, false)
	s.Require().NoError(err)

	timeoutOnClose := s.signed(&ibcchannel.MsgTimeoutOnClose{Signer: s.payer.String()}, nil, nil, s.TestPrivKeys[1])
	blocked, err := s.App.TxConfig().TxDecoder()(timeoutOnClose)
	s.Require().NoError(err)
	active, _ = ctx.CacheContext()
	_, err = s.App.AnteHandler()(active, blocked, false)
	s.Require().ErrorContains(err, "tx contains unsupported message types")

	s.App.AppKeepers.RecoveryLock.Cfg = nil
	inactive, _ := ctx.CacheContext()
	_, err = s.App.AnteHandler()(inactive, decoded, false)
	s.Require().NoError(err)
}

func (s *recoveryLockSuite) TestUnusedListedGranterParity() {
	k := s.App.AppKeepers
	s.enableFeeMarket()
	s.FundAcc(s.payer, sdk.NewCoins(sdk.NewInt64Coin("ujuno", 1_000_000)))
	relay := &types.MsgTransfer{
		Sender: s.payer.String(), Receiver: s.other.String(), SourcePort: "transfer",
		SourceChannel: "channel-0", Token: sdk.NewInt64Coin("ujuno", 500),
		TimeoutTimestamp: uint64(s.Ctx.BlockTime().Add(time.Hour).UnixNano()),
	}
	b := s.App.TxConfig().NewTxBuilder()
	s.Require().NoError(b.SetMsgs(relay))
	b.SetGasLimit(200_000)
	b.SetFeeGranter(s.listed)
	s.Require().NoError(s.anteParity(s.sign(b, s.TestPrivKeys[1])))

	// A listed allowance on a route that spends it is refused, on the fee
	// market route and on the SDK fallback route.
	s.FundAcc(s.listed, sdk.NewCoins(sdk.NewInt64Coin("ujuno", 1_000_000)))
	s.Require().NoError(k.FeeGrantKeeper.GrantAllowance(s.Ctx, s.listed, s.payer, &feegrant.BasicAllowance{}))
	send := &banktypes.MsgSend{FromAddress: s.payer.String(), ToAddress: s.other.String(), Amount: sdk.NewCoins(sdk.NewInt64Coin("ujuno", 500))}
	paid := func() sdk.Tx {
		b := s.App.TxConfig().NewTxBuilder()
		s.Require().NoError(b.SetMsgs(send))
		b.SetGasLimit(200_000)
		b.SetFeeAmount(sdk.NewCoins(sdk.NewInt64Coin("ujuno", 50_000)))
		b.SetFeeGranter(s.listed)
		decoded, err := s.App.TxConfig().TxDecoder()(s.sign(b, s.TestPrivKeys[1]))
		s.Require().NoError(err)
		return decoded
	}
	ctx := s.Ctx.WithBlockHeight(2)
	for _, enabled := range []bool{true, false} {
		market := k.FeeMarketKeeper
		params, err := market.GetParams(s.Ctx)
		s.Require().NoError(err)
		params.Enabled = enabled
		s.Require().NoError(market.SetParams(s.Ctx, params))
		paidTx := paid()
		cached, _ := ctx.CacheContext()
		_, err = s.App.AnteHandler()(cached, paidTx, false)
		s.Require().ErrorIs(err, recoverylock.ErrLocked, "fee market enabled %v", enabled)
		s.Require().ErrorContains(err, "fee grants of listed accounts are not allowed")

		cfg := k.RecoveryLock.Cfg
		k.RecoveryLock.Cfg = nil
		cached, _ = ctx.CacheContext()
		_, err = s.App.AnteHandler()(cached, paidTx, false)
		k.RecoveryLock.Cfg = cfg
		s.Require().NoError(err, "fee market enabled %v", enabled)
	}
}

func (s *recoveryLockSuite) TestMalformedInnerSignerParity() {
	s.enableFeeMarket()
	s.FundAcc(s.payer, sdk.NewCoins(sdk.NewInt64Coin("ujuno", 1_000_000)))
	coins := sdk.NewCoins(sdk.NewInt64Coin("ujuno", 500))
	malformed := &banktypes.MsgSend{FromAddress: "juno1invalid", ToAddress: s.other.String(), Amount: coins}
	fee := sdk.NewCoins(sdk.NewInt64Coin("ujuno", 50_000))
	exec := authz.NewMsgExec(s.payer, []sdk.Msg{malformed})
	s.Require().NoError(s.anteParity(s.signed(&exec, nil, fee, s.TestPrivKeys[1])))

	// A listed signer next to the malformed message is still refused.
	listedSend := &banktypes.MsgSend{FromAddress: s.listed.String(), ToAddress: s.recovery.String(), Amount: coins}
	mixed := authz.NewMsgExec(s.payer, []sdk.Msg{malformed, listedSend})
	decoded, err := s.App.TxConfig().TxDecoder()(s.signed(&mixed, nil, fee, s.TestPrivKeys[1]))
	s.Require().NoError(err)
	cached, _ := s.Ctx.WithBlockHeight(2).CacheContext()
	_, err = s.App.AnteHandler()(cached, decoded, false)
	s.Require().ErrorIs(err, recoverylock.ErrLocked)
	s.Require().ErrorContains(err, "listed accounts require a top-level recovery message")
}

// storeAndInstantiate stores wasm code and instantiates it with {} (sender
// is the unlisted payer). It returns the contract address.
func (s *recoveryLockSuite) storeAndInstantiate(code []byte) string {
	router := s.App.MsgServiceRouter()
	store := &wasmtypes.MsgStoreCode{Sender: s.payer.String(), WASMByteCode: code, InstantiatePermission: &wasmtypes.AllowEverybody}
	rsp, err := router.Handler(store)(s.Ctx, store)
	s.Require().NoError(err)
	var stored wasmtypes.MsgStoreCodeResponse
	s.Require().NoError(s.App.AppCodec().Unmarshal(rsp.Data, &stored))
	init := &wasmtypes.MsgInstantiateContract{Sender: s.payer.String(), CodeID: stored.CodeID, Label: "exit", Msg: []byte(`{}`)}
	rsp, err = router.Handler(init)(s.Ctx, init)
	s.Require().NoError(err)
	var created wasmtypes.MsgInstantiateContractResponse
	s.Require().NoError(s.App.AppCodec().Unmarshal(rsp.Data, &created))
	return created.Address
}

func (s *recoveryLockSuite) policy(ctx sdk.Context, msg sdk.Msg, payer, granter sdk.AccAddress, fee sdk.Coins) error {
	return s.policyTx(ctx, payer, granter, fee, msg)
}

func (s *recoveryLockSuite) policyTx(ctx sdk.Context, payer, granter sdk.AccAddress, fee sdk.Coins, msgs ...sdk.Msg) error {
	b := s.App.TxConfig().NewTxBuilder()
	s.Require().NoError(b.SetMsgs(msgs...))
	if payer != nil {
		b.SetFeePayer(payer)
	}
	if granter != nil {
		b.SetFeeGranter(granter)
	}
	b.SetFeeAmount(fee)
	// Both lock decorators, in the order of the ante handler (the SDK fee
	// and signature decorators run between them there).
	lock := s.App.AppKeepers.RecoveryLock
	_, err := sdk.ChainAnteDecorators(recoverylock.Decorator{L: lock}, recoverylock.ContractDecorator{L: lock})(ctx, b.GetTx(), false)
	return err
}

func (s *recoveryLockSuite) signed(msg sdk.Msg, payer sdk.AccAddress, fee sdk.Coins, keys ...cryptotypes.PrivKey) []byte {
	cfg := s.App.TxConfig()
	b := cfg.NewTxBuilder()
	s.Require().NoError(b.SetMsgs(msg))
	b.SetGasLimit(200000)
	b.SetFeeAmount(fee)
	if payer != nil {
		b.SetFeePayer(payer)
	}

	return s.sign(b, keys...)
}

func (s *recoveryLockSuite) sign(b client.TxBuilder, keys ...cryptotypes.PrivKey) []byte {
	cfg := s.App.TxConfig()
	accountKeeper := s.App.AppKeepers.AccountKeeper
	mode := signing.SignMode(cfg.SignModeHandler().DefaultMode())
	signatures := make([]signing.SignatureV2, len(keys))
	for i, key := range keys {
		account := accountKeeper.GetAccount(s.Ctx, sdk.AccAddress(key.PubKey().Address()))
		signatures[i] = signing.SignatureV2{
			PubKey: key.PubKey(), Sequence: account.GetSequence(),
			Data: &signing.SingleSignatureData{SignMode: mode},
		}
	}
	s.Require().NoError(b.SetSignatures(signatures...))
	for i, key := range keys {
		account := accountKeeper.GetAccount(s.Ctx, sdk.AccAddress(key.PubKey().Address()))
		var err error
		signatures[i], err = tx.SignWithPrivKey(s.Ctx, mode, authsigning.SignerData{
			ChainID: s.Ctx.ChainID(), AccountNumber: account.GetAccountNumber(), Sequence: account.GetSequence(),
		}, b, key, cfg, account.GetSequence())
		s.Require().NoError(err)
	}
	s.Require().NoError(b.SetSignatures(signatures...))
	raw, err := cfg.TxEncoder()(b.GetTx())
	s.Require().NoError(err)
	return raw
}

func (s *recoveryLockSuite) enableFeeMarket() {
	market := s.App.AppKeepers.FeeMarketKeeper
	params, err := market.GetParams(s.Ctx)
	s.Require().NoError(err)
	params.Enabled = true
	params.FeeDenom = "ujuno"
	params.MinBaseGasPrice = math.LegacyMustNewDecFromStr("0.075")
	s.Require().NoError(market.SetParams(s.Ctx, params))
	state, err := market.GetState(s.Ctx)
	s.Require().NoError(err)
	state.BaseGasPrice = params.MinBaseGasPrice
	s.Require().NoError(market.SetState(s.Ctx, state))
	market.SetEnabledHeight(s.Ctx, -1)
}

// anteParity runs the ante handler on raw with the lock active and inactive
// and requires the same error, events, gas and payer balance.
func (s *recoveryLockSuite) anteParity(raw []byte) error {
	k := s.App.AppKeepers
	decoded, err := s.App.TxConfig().TxDecoder()(raw)
	s.Require().NoError(err)
	ctx := s.Ctx.WithBlockHeight(2)
	run := func() (sdk.Events, uint64, sdk.Coins, error) {
		cached, _ := ctx.CacheContext()
		out, err := s.App.AnteHandler()(cached, decoded, false)
		return out.EventManager().Events(), out.GasMeter().GasConsumed(), k.BankKeeper.GetAllBalances(out, s.payer), err
	}
	activeEvents, activeGas, activeBalance, activeErr := run()
	cfg := k.RecoveryLock.Cfg
	k.RecoveryLock.Cfg = nil
	defer func() { k.RecoveryLock.Cfg = cfg }()
	events, gas, balance, err := run()
	if err == nil {
		s.Require().NoError(activeErr)
	} else {
		s.Require().EqualError(activeErr, err.Error())
	}
	s.Require().Equal(events, activeEvents)
	s.Require().Equal(gas, activeGas)
	s.Require().Equal(balance, activeBalance)
	return activeErr
}
