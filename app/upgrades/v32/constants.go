package v32

import (
	storetypes "cosmossdk.io/store/types"

	"github.com/CosmosContracts/juno/v31/app/upgrades"
)

// UpgradeName is the name of the software upgrade plan that contains the
// recovery lock. The plan height must equal
// recoverylock.ReleaseActivationHeight.
const UpgradeName = "v32"

// Upgrade contains the recovery lock for listed wallets. The lock keeps its
// configuration in the binary and adds no module store, so no stores are
// added, deleted or renamed; the table is kept explicit so a future edit is a
// deliberate change.
var Upgrade = upgrades.Upgrade{
	UpgradeName:          UpgradeName,
	CreateUpgradeHandler: CreateV32UpgradeHandler,
	StoreUpgrades: storetypes.StoreUpgrades{
		Added:   []string{},
		Renamed: []storetypes.StoreRename{},
		Deleted: []string{},
	},
}
