package recoverylock

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	wasmtypes "github.com/CosmWasm/wasmd/x/wasm/types"
	"github.com/stretchr/testify/require"

	storetypes "cosmossdk.io/store/types"

	addresscodec "github.com/cosmos/cosmos-sdk/codec/address"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/CosmosContracts/juno/v31/app/recoverylock/core"
)

var errTestQuery = errors.New("test query error")

// testQuerier answers owner_of with a fixed result after consuming gas on
// the query's gas meter.
type testQuerier struct {
	gas   uint64
	res   []byte
	err   error
	panic any
	calls int
}

func (q *testQuerier) QuerySmart(ctx context.Context, _ sdk.AccAddress, _ []byte) ([]byte, error) {
	q.calls++
	sdk.UnwrapSDKContext(ctx).GasMeter().ConsumeGas(q.gas, "test query")
	if q.panic != nil {
		panic(q.panic)
	}
	return q.res, q.err
}

// TestCW721OwnerQuery covers the owner_of query results a contract can give
// and the gas charged for each.
func TestCW721OwnerQuery(t *testing.T) {
	listed := bytes.Repeat([]byte{1}, core.AddrLen)
	recovery := bytes.Repeat([]byte{2}, core.AddrLen)
	payer := bytes.Repeat([]byte{3}, core.AddrLen)
	cfg, err := core.NewConfig([][]byte{listed}, recovery, [][]byte{payer}, 2, 1000)
	require.NoError(t, err)
	ac := addresscodec.NewBech32Codec("juno")
	str := func(b []byte) string {
		s, err := ac.BytesToString(b)
		require.NoError(t, err)
		return s
	}
	spender, contract := str(bytes.Repeat([]byte{4}, core.AddrLen)), str(bytes.Repeat([]byte{5}, 32))
	move := &wasmtypes.MsgExecuteContract{Sender: spender, Contract: contract, Msg: []byte(`{"transfer_nft":{"recipient":"x","token_id":"1"}}`)}
	ownerIs := func(b []byte) []byte { return []byte(`{"owner":"` + str(b) + `","approvals":[]}`) }

	for _, tc := range []struct {
		name    string
		q       *testQuerier
		denied  bool
		charged uint64
	}{
		{"listed owner", &testQuerier{gas: 500, res: ownerIs(listed)}, true, 500},
		{"unlisted owner", &testQuerier{gas: 500, res: ownerIs(payer)}, false, 500},
		{"query error", &testQuerier{gas: 500, err: errTestQuery}, false, 500},
		{"no owner field", &testQuerier{gas: 500, res: []byte(`{"approvals":[]}`)}, false, 500},
		{"owner not an address", &testQuerier{gas: 500, res: []byte(`{"owner":"x"}`)}, false, 500},
		{"answer not JSON", &testQuerier{gas: 500, res: []byte(`x`)}, false, 500},
		{"query out of its gas limit", &testQuerier{gas: CW721OwnerQueryGas + 1, res: ownerIs(listed)}, false, CW721OwnerQueryGas},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := &Lock{Cfg: cfg, addr: ac, querier: tc.q}
			ctx := sdk.Context{}.WithContext(context.Background()).WithBlockHeight(2).WithBlockTime(time.Unix(999, 0)).
				WithGasMeter(storetypes.NewGasMeter(10_000_000))
			err := l.checkCW721Approval(ctx, move)
			if tc.denied {
				require.ErrorIs(t, err, ErrLocked)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, 1, tc.q.calls)
			require.Equal(t, tc.charged, ctx.GasMeter().GasConsumed())
		})
	}

	t.Run("other panics are passed on", func(t *testing.T) {
		l := &Lock{Cfg: cfg, addr: ac, querier: &testQuerier{panic: "boom"}}
		ctx := sdk.Context{}.WithContext(context.Background()).WithGasMeter(storetypes.NewGasMeter(10_000_000))
		require.PanicsWithValue(t, "boom", func() { _ = l.checkCW721Approval(ctx, move) })
	})

	t.Run("transaction out of gas after the query", func(t *testing.T) {
		l := &Lock{Cfg: cfg, addr: ac, querier: &testQuerier{gas: 500, res: ownerIs(payer)}}
		ctx := sdk.Context{}.WithContext(context.Background()).WithGasMeter(storetypes.NewGasMeter(100))
		require.Panics(t, func() { _ = l.checkCW721Approval(ctx, move) })
	})

	t.Run("listed sender is not queried", func(t *testing.T) {
		q := &testQuerier{gas: 500, res: ownerIs(listed)}
		l := &Lock{Cfg: cfg, addr: ac, querier: q}
		ctx := sdk.Context{}.WithContext(context.Background()).WithGasMeter(storetypes.NewGasMeter(10_000_000))
		own := &wasmtypes.MsgExecuteContract{Sender: str(listed), Contract: contract, Msg: move.Msg}
		require.NoError(t, l.checkCW721Approval(ctx, own))
		require.Zero(t, q.calls)
		require.Zero(t, ctx.GasMeter().GasConsumed())
	})
}
