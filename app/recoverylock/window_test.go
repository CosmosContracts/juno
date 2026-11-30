package recoverylock

import (
	"bytes"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/CosmosContracts/juno/v31/app/recoverylock/core"
)

func TestRecoveryLockWindow(t *testing.T) {
	listed := bytes.Repeat([]byte{1}, core.AddrLen)
	recovery := bytes.Repeat([]byte{2}, core.AddrLen)
	payer := bytes.Repeat([]byte{3}, core.AddrLen)
	cfg, err := core.NewConfig([][]byte{listed}, recovery, [][]byte{payer}, 10, 1000)
	require.NoError(t, err)
	lock := &Lock{Cfg: cfg, lastHeight: func() int64 { return 9 }}
	atStart := sdk.Context{}.WithBlockHeight(10).WithBlockTime(time.Unix(999, 0))

	require.False(t, lock.active(atStart.WithBlockHeight(9)))
	require.True(t, lock.active(atStart))
	require.False(t, lock.active(atStart.WithBlockTime(time.Unix(1000, 0))))
	require.True(t, lock.active(atStart.WithBlockHeight(9).WithIsCheckTx(true)))
	require.True(t, lock.active(sdk.Context{}.WithIsCheckTx(true)))
	require.False(t, lock.active(atStart.WithIsCheckTx(true).WithBlockTime(time.Unix(1000, 0))))
}
