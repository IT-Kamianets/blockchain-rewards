package rewards

import (
	autocliv1 "cosmossdk.io/api/cosmos/autocli/v1"

	"github.com/IT-Kamianets/blockchain-rewards/x/rewards/types"
)

// AutoCLIOptions describes `<chain>d tx rewards ...` and `<chain>d query rewards ...`.
func (am AppModule) AutoCLIOptions() *autocliv1.ModuleOptions {
	return &autocliv1.ModuleOptions{
		Query: &autocliv1.ServiceCommandDescriptor{
			Service: types.Query_serviceDesc.ServiceName,
			RpcCommandOptions: []*autocliv1.RpcCommandOptions{
				{RpcMethod: "Params", Use: "params", Short: "Show the module parameters"},
				{RpcMethod: "Program", Use: "program [id]", Short: "Show a program", PositionalArgs: []*autocliv1.PositionalArgDescriptor{{ProtoField: "id"}}},
				{RpcMethod: "Programs", Use: "programs", Short: "List the programs"},
				{RpcMethod: "Weights", Use: "weights [program-id]", Short: "List the weights of a program", PositionalArgs: []*autocliv1.PositionalArgDescriptor{{ProtoField: "program_id"}}},
			},
		},
		Tx: &autocliv1.ServiceCommandDescriptor{
			Service: types.Msg_serviceDesc.ServiceName,
			RpcCommandOptions: []*autocliv1.RpcCommandOptions{
				{RpcMethod: "UpdateParams", Skip: true},
				{
					RpcMethod: "CreateProgram",
					Use:       "create-program [name] [budget] [amount-per-payout] [start-time] [end-time] [interval]",
					Short:     "Create a reward program and move its budget to the module",
					Long: "Create a reward program and move its budget to the module. It pays every interval, or, with " +
						"--epoch-identifier and no interval, at the end of each epoch of the chain's x/epochs module.",
					Example: `create-program "weekly activity" 1000000udemo 10000udemo 2027-01-01T00:00:00Z 2027-12-31T00:00:00Z 604800s --from alice
create-program "weekly activity" 1000000udemo 10000udemo 2027-01-01T00:00:00Z 2027-12-31T00:00:00Z --epoch-identifier week --from alice`,
					PositionalArgs: []*autocliv1.PositionalArgDescriptor{
						{ProtoField: "name"}, {ProtoField: "budget"}, {ProtoField: "amount_per_payout"},
						{ProtoField: "start_time"}, {ProtoField: "end_time"}, {ProtoField: "interval", Optional: true},
					},
				},
				{
					RpcMethod:      "FundProgram",
					Use:            "fund-program [program-id] [amount]",
					Short:          "Add to the budget of your program",
					PositionalArgs: []*autocliv1.PositionalArgDescriptor{{ProtoField: "program_id"}, {ProtoField: "amount"}},
				},
				{
					RpcMethod:      "ReportWeights",
					Use:            "report-weights [program-id] [weight-json]...",
					Short:          "Replace the weights of a program; one JSON object per recipient",
					Example:        `report-weights 1 '{"address":"demo1...","weight":"3"}' '{"address":"demo1...","weight":"1"}' --from reporter`,
					PositionalArgs: []*autocliv1.PositionalArgDescriptor{{ProtoField: "program_id"}, {ProtoField: "weights", Varargs: true}},
				},
				{
					RpcMethod:      "CancelProgram",
					Use:            "cancel-program [program-id]",
					Short:          "End your program now and get the rest of the budget back",
					PositionalArgs: []*autocliv1.PositionalArgDescriptor{{ProtoField: "program_id"}},
				},
			},
		},
	}
}
