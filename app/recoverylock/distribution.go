package recoverylock

import (
	"context"

	sdk "github.com/cosmos/cosmos-sdk/types"
	distrkeeper "github.com/cosmos/cosmos-sdk/x/distribution/keeper"
)

// LazyDistribution reads the keeper constructed after staking.
type LazyDistribution struct {
	Keeper *distrkeeper.Keeper
}

func (d *LazyDistribution) GetDelegatorWithdrawAddr(ctx context.Context, address sdk.AccAddress) (sdk.AccAddress, error) {
	return d.Keeper.GetDelegatorWithdrawAddr(ctx, address)
}
