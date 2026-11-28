package rewards

import (
	"math/rand"

	"github.com/cosmos/cosmos-sdk/types/module"
	simtypes "github.com/cosmos/cosmos-sdk/types/simulation"
	"github.com/cosmos/cosmos-sdk/x/simulation"

	rsim "github.com/IT-Kamianets/blockchain-rewards/x/rewards/simulation"
	"github.com/IT-Kamianets/blockchain-rewards/x/rewards/types"
)

// GenerateGenesisState: default params and no programs.
func (AppModule) GenerateGenesisState(simState *module.SimulationState) {
	simState.GenState[types.ModuleName] = simState.Cdc.MustMarshalJSON(types.DefaultGenesis())
}

// RegisterStoreDecoder registers nothing: collections decode themselves.
func (AppModule) RegisterStoreDecoder(simtypes.StoreDecoderRegistry) {}

// WeightedOperations create programs, report weights and cancel; the end
// blocker pays out in between.
func (am AppModule) WeightedOperations(simState module.SimulationState) []simtypes.WeightedOperation {
	weight := func(key string, def int) int {
		var w int
		simState.AppParams.GetOrGenerate(key, &w, nil, func(*rand.Rand) { w = def })
		return w
	}
	return []simtypes.WeightedOperation{
		simulation.NewWeightedOperation(weight("op_weight_msg_rewards_create_program", 20),
			rsim.SimulateMsgCreateProgram(am.authKeeper, am.bankKeeper, am.keeper, simState.TxConfig)),
		simulation.NewWeightedOperation(weight("op_weight_msg_rewards_report_weights", 50),
			rsim.SimulateMsgReportWeights(am.authKeeper, am.bankKeeper, am.keeper, simState.TxConfig)),
		simulation.NewWeightedOperation(weight("op_weight_msg_rewards_cancel_program", 5),
			rsim.SimulateMsgCancelProgram(am.authKeeper, am.bankKeeper, am.keeper, simState.TxConfig)),
	}
}

// ProposalMsgs returns no governance proposals.
func (AppModule) ProposalMsgs(module.SimulationState) []simtypes.WeightedProposalMsg { return nil }
