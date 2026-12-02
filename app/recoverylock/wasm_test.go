package recoverylock

import (
	"bytes"
	"testing"
	"time"

	wasmvmtypes "github.com/CosmWasm/wasmvm/v3/types"
	"github.com/stretchr/testify/require"

	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/CosmosContracts/juno/v31/app/recoverylock/core"
)

type testMessenger struct {
	called bool
}

func (m *testMessenger) DispatchMsg(_ sdk.Context, _ sdk.AccAddress, _ string, _ wasmvmtypes.CosmosMsg) ([]sdk.Event, [][]byte, [][]*codectypes.Any, error) {
	m.called = true
	return nil, nil, nil, nil
}

func TestRecoveryLockWasmMessenger(t *testing.T) {
	listed := bytes.Repeat([]byte{1}, core.AddrLen)
	recovery := bytes.Repeat([]byte{2}, core.AddrLen)
	payer := bytes.Repeat([]byte{3}, core.AddrLen)
	cfg, err := core.NewConfig([][]byte{listed}, recovery, [][]byte{payer}, 2, 1000)
	require.NoError(t, err)
	next := &testMessenger{}
	m := WasmMessenger{Next: next, Lock: &Lock{Cfg: cfg}}
	ctx := sdk.Context{}.WithBlockHeight(2).WithBlockTime(time.Unix(999, 0))
	msg := wasmvmtypes.CosmosMsg{Custom: []byte(`{"burn_tokens":{}}`)}
	events, data, responses, err := m.DispatchMsg(ctx, listed, "", msg)
	require.ErrorIs(t, err, ErrLocked)
	require.Nil(t, events)
	require.Nil(t, data)
	require.Nil(t, responses)
	require.False(t, next.called)
	events, data, responses, err = m.DispatchMsg(ctx, recovery, "", msg)
	require.NoError(t, err)
	require.Nil(t, events)
	require.Nil(t, data)
	require.Nil(t, responses)
	require.True(t, next.called)
}
