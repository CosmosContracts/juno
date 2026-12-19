package emergency_test

import (
	"encoding/hex"
	"errors"
	"testing"

	"github.com/CosmWasm/wasmd/x/wasm/keeper/wasmtesting"
	wasmvm "github.com/CosmWasm/wasmvm/v3"
	wasmvmtypes "github.com/CosmWasm/wasmvm/v3/types"
	"github.com/stretchr/testify/require"

	"github.com/CosmosContracts/juno/v31/app/emergency"
)

const triggerChecksum = "08fda7536abcb652210878045e41eb5c52749ad669e86e63c377fe795b91e162"

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	require.NoError(t, err)
	return b
}

func env(chainID string, height int64) wasmvmtypes.Env {
	return wasmvmtypes.Env{Block: wasmvmtypes.BlockInfo{ChainID: chainID, Height: uint64(height)}}
}

func TestIsBlocked(t *testing.T) {
	blocked := mustHex(t, triggerChecksum)
	other := mustHex(t, "0000000000000000000000000000000000000000000000000000000000000000")

	require.True(t, emergency.IsBlocked("juno-1", emergency.HaltHeight, blocked))
	require.True(t, emergency.IsBlocked("juno-1", emergency.HaltHeight+1_000_000, blocked))
	// replay of earlier blocks is unchanged
	require.False(t, emergency.IsBlocked("juno-1", emergency.HaltHeight-1, blocked))
	// other chains are not affected
	require.False(t, emergency.IsBlocked("uni-7", emergency.HaltHeight, blocked))
	require.False(t, emergency.IsBlocked("juno-1", emergency.HaltHeight, other))
}

func TestWrapWasmEngineBlocksEveryEntryPoint(t *testing.T) {
	calls := 0
	ok := func() { calls++ }
	inner := &wasmtesting.MockWasmEngine{
		InstantiateFn: func(wasmvm.Checksum, wasmvmtypes.Env, wasmvmtypes.MessageInfo, []byte, wasmvm.KVStore, wasmvm.GoAPI, wasmvm.Querier, wasmvm.GasMeter, uint64, wasmvmtypes.UFraction) (*wasmvmtypes.ContractResult, uint64, error) {
			ok()
			return &wasmvmtypes.ContractResult{Ok: &wasmvmtypes.Response{}}, 1, nil
		},
		ExecuteFn: func(wasmvm.Checksum, wasmvmtypes.Env, wasmvmtypes.MessageInfo, []byte, wasmvm.KVStore, wasmvm.GoAPI, wasmvm.Querier, wasmvm.GasMeter, uint64, wasmvmtypes.UFraction) (*wasmvmtypes.ContractResult, uint64, error) {
			ok()
			return &wasmvmtypes.ContractResult{Ok: &wasmvmtypes.Response{}}, 1, nil
		},
		QueryFn: func(wasmvm.Checksum, wasmvmtypes.Env, []byte, wasmvm.KVStore, wasmvm.GoAPI, wasmvm.Querier, wasmvm.GasMeter, uint64, wasmvmtypes.UFraction) (*wasmvmtypes.QueryResult, uint64, error) {
			ok()
			return &wasmvmtypes.QueryResult{Ok: []byte(`{}`)}, 1, nil
		},
		MigrateFn: func(wasmvm.Checksum, wasmvmtypes.Env, []byte, wasmvm.KVStore, wasmvm.GoAPI, wasmvm.Querier, wasmvm.GasMeter, uint64, wasmvmtypes.UFraction) (*wasmvmtypes.ContractResult, uint64, error) {
			ok()
			return &wasmvmtypes.ContractResult{Ok: &wasmvmtypes.Response{}}, 1, nil
		},
		SudoFn: func(wasmvm.Checksum, wasmvmtypes.Env, []byte, wasmvm.KVStore, wasmvm.GoAPI, wasmvm.Querier, wasmvm.GasMeter, uint64, wasmvmtypes.UFraction) (*wasmvmtypes.ContractResult, uint64, error) {
			ok()
			return &wasmvmtypes.ContractResult{Ok: &wasmvmtypes.Response{}}, 1, nil
		},
		ReplyFn: func(wasmvm.Checksum, wasmvmtypes.Env, wasmvmtypes.Reply, wasmvm.KVStore, wasmvm.GoAPI, wasmvm.Querier, wasmvm.GasMeter, uint64, wasmvmtypes.UFraction) (*wasmvmtypes.ContractResult, uint64, error) {
			ok()
			return &wasmvmtypes.ContractResult{Ok: &wasmvmtypes.Response{}}, 1, nil
		},
		IBCPacketReceiveFn: func(wasmvm.Checksum, wasmvmtypes.Env, wasmvmtypes.IBCPacketReceiveMsg, wasmvm.KVStore, wasmvm.GoAPI, wasmvm.Querier, wasmvm.GasMeter, uint64, wasmvmtypes.UFraction) (*wasmvmtypes.IBCReceiveResult, uint64, error) {
			ok()
			return &wasmvmtypes.IBCReceiveResult{Ok: &wasmvmtypes.IBCReceiveResponse{}}, 1, nil
		},
	}
	engine := emergency.WrapWasmEngine(inner)
	blocked := mustHex(t, triggerChecksum)
	allowed := mustHex(t, "1111111111111111111111111111111111111111111111111111111111111111")

	run := func(checksum []byte, e wasmvmtypes.Env) []error {
		var errs []error
		_, _, err := engine.Instantiate(checksum, e, wasmvmtypes.MessageInfo{}, nil, nil, wasmvm.GoAPI{}, nil, nil, 0, wasmvmtypes.UFraction{})
		errs = append(errs, err)
		_, _, err = engine.Execute(checksum, e, wasmvmtypes.MessageInfo{}, nil, nil, wasmvm.GoAPI{}, nil, nil, 0, wasmvmtypes.UFraction{})
		errs = append(errs, err)
		_, _, err = engine.Query(checksum, e, nil, nil, wasmvm.GoAPI{}, nil, nil, 0, wasmvmtypes.UFraction{})
		errs = append(errs, err)
		_, _, err = engine.Migrate(checksum, e, nil, nil, wasmvm.GoAPI{}, nil, nil, 0, wasmvmtypes.UFraction{})
		errs = append(errs, err)
		_, _, err = engine.Sudo(checksum, e, nil, nil, wasmvm.GoAPI{}, nil, nil, 0, wasmvmtypes.UFraction{})
		errs = append(errs, err)
		_, _, err = engine.Reply(checksum, e, wasmvmtypes.Reply{}, nil, wasmvm.GoAPI{}, nil, nil, 0, wasmvmtypes.UFraction{})
		errs = append(errs, err)
		_, _, err = engine.IBCPacketReceive(checksum, e, wasmvmtypes.IBCPacketReceiveMsg{}, nil, wasmvm.GoAPI{}, nil, nil, 0, wasmvmtypes.UFraction{})
		errs = append(errs, err)
		return errs
	}

	// blocked checksum at the halt height: every entry point fails before the VM, with zero gas
	for _, err := range run(blocked, env("juno-1", emergency.HaltHeight)) {
		require.True(t, errors.Is(err, emergency.ErrBlockedCode), "got %v", err)
	}
	require.Equal(t, 0, calls)
	_, gas, _ := engine.Execute(blocked, env("juno-1", emergency.HaltHeight), wasmvmtypes.MessageInfo{}, nil, nil, wasmvm.GoAPI{}, nil, nil, 0, wasmvmtypes.UFraction{})
	require.Zero(t, gas)

	// same checksum before the halt height, on another chain, or another checksum: passes through
	for _, tc := range []struct {
		checksum []byte
		env      wasmvmtypes.Env
	}{
		{blocked, env("juno-1", emergency.HaltHeight-1)},
		{blocked, env("uni-7", emergency.HaltHeight)},
		{allowed, env("juno-1", emergency.HaltHeight)},
	} {
		calls = 0
		for _, err := range run(tc.checksum, tc.env) {
			require.NoError(t, err)
		}
		require.Equal(t, 7, calls)
	}
}
