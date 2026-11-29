// Package simulation sends random rewards messages during the Cosmos SDK
// simulation.
package simulation

import (
	"math/rand"
	"time"

	"cosmossdk.io/math"
	"github.com/cosmos/cosmos-sdk/baseapp"
	"github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/codec"
	sdk "github.com/cosmos/cosmos-sdk/types"
	simtypes "github.com/cosmos/cosmos-sdk/types/simulation"
	"github.com/cosmos/cosmos-sdk/x/simulation"

	"github.com/IT-Kamianets/blockchain-rewards/x/rewards/keeper"
	"github.com/IT-Kamianets/blockchain-rewards/x/rewards/types"
)

func deliver(r *rand.Rand, app *baseapp.BaseApp, ctx sdk.Context, txGen client.TxConfig,
	ak types.AuthKeeper, bk types.BankKeeper, acc simtypes.Account, msg sdk.Msg, spent sdk.Coins,
) (simtypes.OperationMsg, []simtypes.FutureOperation, error) {
	return simulation.GenAndDeliverTxWithRandFees(simulation.OperationInput{
		R: r, App: app, TxGen: txGen, Cdc: codec.NewProtoCodec(nil), Msg: msg, CoinsSpentInMsg: spent,
		Context: ctx, SimAccount: acc, AccountKeeper: ak, Bankkeeper: bk, ModuleName: types.ModuleName,
	})
}

// DefaultEpochIdentifiers are the epochs of the default x/epochs genesis; on
// chains with x/epochs the simulation creates programs on those that exist.
var DefaultEpochIdentifiers = []string{"minute", "hour", "day", "week"}

// randomEpoch returns an existing default epoch half of the time on chains
// with x/epochs, and "" (a time schedule) otherwise.
func randomEpoch(r *rand.Rand, ctx sdk.Context, k keeper.Keeper) string {
	if !k.HasEpochs() || r.Intn(2) == 0 {
		return ""
	}
	var ids []string
	for _, id := range DefaultEpochIdentifiers {
		if k.EpochExists(ctx, id) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return ""
	}
	return ids[r.Intn(len(ids))]
}

// SimulateMsgCreateProgram creates a program with part of an account's
// spendable balance of its largest denom, on a time schedule or, on chains
// with x/epochs, sometimes on an epoch.
func SimulateMsgCreateProgram(ak types.AuthKeeper, bk types.BankKeeper, k keeper.Keeper, txGen client.TxConfig) simtypes.Operation {
	return func(r *rand.Rand, app *baseapp.BaseApp, ctx sdk.Context, accs []simtypes.Account, _ string,
	) (simtypes.OperationMsg, []simtypes.FutureOperation, error) {
		typeURL := sdk.MsgTypeURL(&types.MsgCreateProgram{})
		acc, _ := simtypes.RandomAcc(r, accs)
		spendable := bk.SpendableCoins(ctx, acc.Address)
		if spendable.Empty() {
			return simtypes.NoOpMsg(types.ModuleName, typeURL, "no funds"), nil, nil
		}
		c := spendable[r.Intn(len(spendable))]
		budget := c.Amount.QuoRaw(10)
		if budget.LT(math.NewInt(100)) {
			return simtypes.NoOpMsg(types.ModuleName, typeURL, "balance too small"), nil, nil
		}
		start := ctx.BlockTime().Add(time.Duration(r.Intn(60)) * time.Second)
		msg := &types.MsgCreateProgram{
			Creator:         acc.Address.String(),
			Name:            simtypes.RandStringOfLength(r, 10),
			Budget:          sdk.NewCoins(sdk.NewCoin(c.Denom, budget)),
			AmountPerPayout: sdk.NewCoins(sdk.NewCoin(c.Denom, budget.QuoRaw(int64(2+r.Intn(10))))),
			StartTime:       start,
			EndTime:         start.Add(time.Duration(60+r.Intn(600)) * time.Second),
			Interval:        time.Duration(5+r.Intn(30)) * time.Second,
		}
		if epoch := randomEpoch(r, ctx, k); epoch != "" {
			msg.EpochIdentifier = epoch
			msg.Interval = 0
			msg.EndTime = start.Add(time.Duration(1+r.Intn(30)) * 24 * time.Hour)
		}
		return deliver(r, app, ctx, txGen, ak, bk, acc, msg, msg.Budget)
	}
}

// randomActive picks an active program and its creator among the accounts.
func randomActive(r *rand.Rand, ctx sdk.Context, k keeper.Keeper, accs []simtypes.Account) (types.Program, simtypes.Account, bool) {
	var ps []types.Program
	_ = k.Programs.Walk(ctx, nil, func(_ uint64, p types.Program) (bool, error) {
		if !p.Ended {
			ps = append(ps, p)
		}
		return false, nil
	})
	if len(ps) == 0 {
		return types.Program{}, simtypes.Account{}, false
	}
	p := ps[r.Intn(len(ps))]
	for _, a := range accs {
		if a.Address.String() == p.Creator {
			return p, a, true
		}
	}
	return types.Program{}, simtypes.Account{}, false
}

// SimulateMsgReportWeights reports random weights for a few accounts.
func SimulateMsgReportWeights(ak types.AuthKeeper, bk types.BankKeeper, k keeper.Keeper, txGen client.TxConfig) simtypes.Operation {
	return func(r *rand.Rand, app *baseapp.BaseApp, ctx sdk.Context, accs []simtypes.Account, _ string,
	) (simtypes.OperationMsg, []simtypes.FutureOperation, error) {
		p, creator, ok := randomActive(r, ctx, k, accs)
		if !ok {
			return simtypes.NoOpMsg(types.ModuleName, sdk.MsgTypeURL(&types.MsgReportWeights{}), "no active program"), nil, nil
		}
		seen := map[string]bool{}
		var ws []types.Weight
		for i := 0; i < 1+r.Intn(5); i++ {
			a, _ := simtypes.RandomAcc(r, accs)
			if seen[a.Address.String()] {
				continue
			}
			seen[a.Address.String()] = true
			ws = append(ws, types.Weight{Address: a.Address.String(), Weight: uint64(1 + r.Intn(100))})
		}
		msg := &types.MsgReportWeights{Reporter: creator.Address.String(), ProgramId: p.Id, Weights: ws}
		return deliver(r, app, ctx, txGen, ak, bk, creator, msg, nil)
	}
}

// SimulateMsgCancelProgram cancels a random active program.
func SimulateMsgCancelProgram(ak types.AuthKeeper, bk types.BankKeeper, k keeper.Keeper, txGen client.TxConfig) simtypes.Operation {
	return func(r *rand.Rand, app *baseapp.BaseApp, ctx sdk.Context, accs []simtypes.Account, _ string,
	) (simtypes.OperationMsg, []simtypes.FutureOperation, error) {
		p, creator, ok := randomActive(r, ctx, k, accs)
		if !ok {
			return simtypes.NoOpMsg(types.ModuleName, sdk.MsgTypeURL(&types.MsgCancelProgram{}), "no active program"), nil, nil
		}
		return deliver(r, app, ctx, txGen, ak, bk, creator, &types.MsgCancelProgram{Creator: creator.Address.String(), ProgramId: p.Id}, nil)
	}
}
