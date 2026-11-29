package rewards

import (
	"cosmossdk.io/core/address"
	"cosmossdk.io/core/appmodule"
	"cosmossdk.io/core/store"
	"cosmossdk.io/depinject"
	"cosmossdk.io/depinject/appconfig"
	"github.com/cosmos/cosmos-sdk/codec"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	epochstypes "github.com/cosmos/cosmos-sdk/x/epochs/types"

	"github.com/IT-Kamianets/blockchain-rewards/x/rewards/keeper"
	"github.com/IT-Kamianets/blockchain-rewards/x/rewards/types"
)

var _ depinject.OnePerModuleType = AppModule{}

// IsOnePerModuleType implements depinject.OnePerModuleType.
func (AppModule) IsOnePerModuleType() {}

func init() {
	appconfig.Register(&types.Module{}, appconfig.Provide(ProvideModule))
}

// ModuleInputs are what the module needs from the app.
type ModuleInputs struct {
	depinject.In

	Config       *types.Module
	StoreService store.KVStoreService
	Cdc          codec.Codec
	AddressCodec address.Codec

	AuthKeeper types.AuthKeeper
	BankKeeper types.BankKeeper
	// EpochsKeeper is the x/epochs keeper when the chain has that module.
	EpochsKeeper types.EpochsKeeper `optional:"true"`
}

// ModuleOutputs are what the module gives the app.
type ModuleOutputs struct {
	depinject.Out

	RewardsKeeper keeper.Keeper
	Module        appmodule.AppModule
	// EpochHooks are picked up by x/epochs when the chain has it; otherwise
	// nothing uses them.
	EpochHooks epochstypes.EpochHooksWrapper
}

// ProvideModule creates the keeper and the module for depinject. The
// authority defaults to the governance module. When the chain has x/epochs,
// programs may pay on its epochs.
func ProvideModule(in ModuleInputs) ModuleOutputs {
	authority := authtypes.NewModuleAddress(types.GovModuleName)
	if in.Config.Authority != "" {
		authority = authtypes.NewModuleAddressOrBech32Address(in.Config.Authority)
	}
	var opts []keeper.Option
	if in.EpochsKeeper != nil {
		opts = append(opts, keeper.WithEpochsKeeper(in.EpochsKeeper))
	}
	k := keeper.NewKeeper(in.StoreService, in.Cdc, in.AddressCodec, authority, in.BankKeeper, opts...)
	return ModuleOutputs{
		RewardsKeeper: k,
		Module:        NewAppModule(in.Cdc, k, in.AuthKeeper, in.BankKeeper),
		EpochHooks:    epochstypes.EpochHooksWrapper{EpochHooks: k.EpochHooks()},
	}
}
