# blockchain-rewards

Reward programs for chains of the
[IT Kamianets Chain Framework](https://chain.itkamianets.com), as a Cosmos SDK
module: a budget in any coin or token, paid out on a schedule to recipients in
proportion to reported weights.

This is for application rewards: paying users for activity, liquidity or
participation. Staking rewards stay with the Cosmos SDK distribution module,
which this module does not touch.

```
go get github.com/IT-Kamianets/blockchain-rewards
```

Built on Cosmos SDK v0.55 and [blockchain-core](https://github.com/IT-Kamianets/blockchain-core)
v0.2.0; the built program needs the
[replace block](https://github.com/IT-Kamianets/blockchain-core#the-replace-block).

## How a program works

1. An account creates a program with a budget, an amount per payout, a start,
   an end and an interval. The budget moves into the module account at once.
2. The reporter (the creator, or another account named at creation, or a module
   through `Keeper.SetWeights`) reports weights: who gets which share.
3. At each payout time the end blocker pays `min(amount_per_payout, remaining)`
   to the recipients in proportion to their weights. Shares are rounded down; the
   remainder stays in the budget. Without weights the program is paused.
4. At the end time, when the budget is spent, or when the creator cancels, the
   program ends and the rest of the budget goes back to the creator.

Weights stay until they are replaced, so a steady program reports once.

## Payouts on epochs

On a chain with the Cosmos SDK
[x/epochs](https://github.com/cosmos/cosmos-sdk/tree/main/x/epochs) module, a
program can pay at the end of each epoch instead of every interval: create it
with `epoch_identifier` set to an epoch of the chain (for example `day` or
`week`) and no interval.

- An epoch program pays once each time its epoch ends (x/epochs `AfterEpochEnd`)
  while the block time is from `start_time` to before `end_time`. Epoch ends
  before the start are skipped.
- It still ends at `end_time` (in the end blocker, with no epoch end needed),
  when the budget is spent, or when the creator cancels. Its `next_payout` holds
  the `end_time`.
- The `rewards_payout` event of an epoch payout also has `epoch`, the number of
  the epoch that ended.
- Each program pays in its own cached context: a program that fails is logged
  and skipped, and the other programs and the other modules' epoch hooks are not
  affected.
- A chain without x/epochs refuses epoch programs; time programs work as before
  and stay the default.

## Messages

| Message | Signer | |
|---|---|---|
| `MsgCreateProgram{creator, name, reporter, budget, amount_per_payout, start_time, end_time, interval, epoch_identifier}` | creator | Start not in the past, end after start, every payout denom in the budget. Either an interval of at least one second, or an `epoch_identifier` that exists in x/epochs and a zero interval. Returns the id. |
| `MsgFundProgram{creator, program_id, amount}` | creator | Adds to the budget. |
| `MsgReportWeights{reporter, program_id, weights}` | reporter | Replaces the weights. Unique valid addresses, positive weights, at most `max_recipients`, no addresses the bank module blocks (module accounts). |
| `MsgCancelProgram{creator, program_id}` | creator | Ends the program now and returns what is left. |
| `MsgUpdateParams{authority, params}` | governance | `max_recipients` (default 1000) bounds the work of one payout. |

## From another module

```go
// Report the weights of a program, for example activity counted on chain.
err := rewardsKeeper.SetWeights(ctx, programID, []rewardstypes.Weight{
	{Address: "demo1...", Weight: 3},
	{Address: "demo1...", Weight: 1},
})
```

`SetWeights` checks the same rules as `MsgReportWeights`, except the signer.

## Queries

| Query | REST |
|---|---|
| `Params` | `GET /itkamianets/rewards/v1/params` |
| `Program{id}`, `Programs` | `GET /itkamianets/rewards/v1/programs/{id}`, `/programs` |
| `Weights{program_id}` | `GET /itkamianets/rewards/v1/programs/{program_id}/weights` |

## CLI

```
demod tx rewards create-program "weekly activity" 1000000udemo 10000udemo 2027-01-01T00:00:00Z 2027-12-31T00:00:00Z 604800s --from alice
demod tx rewards create-program "weekly activity" 1000000udemo 10000udemo 2027-01-01T00:00:00Z 2027-12-31T00:00:00Z --epoch-identifier week --from alice
demod tx rewards report-weights 1 '{"address":"demo1...","weight":"3"}' '{"address":"demo1...","weight":"1"}' --from alice
demod tx rewards fund-program 1 500000udemo --from alice
demod tx rewards cancel-program 1 --from alice
demod query rewards program 1
```

## Events

`rewards_program_created`, `rewards_program_funded`, `rewards_weights_reported`,
`rewards_payout` (with `program`, `amount`, `recipients`, and `epoch` on epoch
programs), `rewards_program_ended`
(with `refund` and `reason`: `end_time`, `budget_spent` or `cancelled`).

## Adding it to a chain

```go
import (
	_ "github.com/IT-Kamianets/blockchain-rewards/x/rewards/module"
	rewardstypes "github.com/IT-Kamianets/blockchain-rewards/x/rewards/types"
)

// moduleAccPerms: the module account only holds budgets, no permissions.
{Account: rewardstypes.ModuleName},
// InitGenesis order and EndBlockers order:
rewardstypes.ModuleName,
// Modules:
{Name: rewardstypes.ModuleName, Config: appconfig.WrapAny(&rewardstypes.Module{})},
```

Add the module account to the bank module's blocked addresses (Ignite does this
for module accounts by default), so nobody sends coins to it by mistake.

### With x/epochs

With depinject there is nothing more to do: when the app config has x/epochs
(`_ "github.com/cosmos/cosmos-sdk/x/epochs"`, `epochsmodulev1.Module{}` and
`epochs` in the begin blockers), the rewards module gets the epochs keeper and
x/epochs picks up the rewards epoch hooks (`EpochHooksWrapper`). Without
x/epochs nothing changes.

A chain that wires keepers by hand passes the epochs keeper to the rewards
keeper and registers the hooks:

```go
rewardsKeeper := rewardskeeper.NewKeeper(storeService, cdc, addressCodec, authority, bankKeeper,
	rewardskeeper.WithEpochsKeeper(&epochsKeeper)) // the x/epochs keeper methods take a pointer
epochsKeeper.SetHooks(epochstypes.NewMultiEpochHooks(
	rewardsKeeper.EpochHooks(),
	// the epoch hooks of other modules
))
```

## Design notes

- Due payouts are found through a queue ordered by payout time, so the end
  blocker never walks programs that are not due. Epoch programs are indexed by
  epoch identifier, so an epoch end walks only the programs on that epoch.
- A program that misses payout slots (no blocks for a while) pays once and moves
  to the next slot after the block time; it never pays twice for one block.
- Payout amounts are integer arithmetic only; dust stays in the budget and is
  refunded at the end.

## Development

```
make vet test     # go vet, go test -race (on blockchain-testing, includes a network)
make proto-gen    # needs buf
```

## License

MIT
