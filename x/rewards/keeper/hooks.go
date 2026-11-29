package keeper

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"cosmossdk.io/collections"
	sdk "github.com/cosmos/cosmos-sdk/types"
	epochstypes "github.com/cosmos/cosmos-sdk/x/epochs/types"

	"github.com/IT-Kamianets/blockchain-rewards/x/rewards/types"
)

// Hooks pay the programs on epochs when an epoch of the chain's x/epochs
// module ends. Register them with the x/epochs keeper:
//
//	epochsKeeper.SetHooks(epochstypes.NewMultiEpochHooks(rewardsKeeper.EpochHooks()))
//
// With depinject the module provides them and x/epochs picks them up.
type Hooks struct{ k Keeper }

var _ epochstypes.EpochHooks = Hooks{}

// EpochHooks returns the x/epochs hooks of the keeper.
func (k Keeper) EpochHooks() Hooks { return Hooks{k: k} }

// AfterEpochEnd pays every active program on this epoch.
func (h Hooks) AfterEpochEnd(ctx context.Context, epochIdentifier string, epochNumber int64) error {
	return h.k.AfterEpochEnd(ctx, epochIdentifier, epochNumber)
}

// BeforeEpochStart does nothing.
func (Hooks) BeforeEpochStart(context.Context, string, int64) error { return nil }

// AfterEpochEnd pays every active program on the epoch that ended. Programs
// that have not started are skipped; programs past their end time end. Each
// program runs in its own cached context: one that fails is logged and left as
// it was, and the others still pay. It returns an error only when the programs
// cannot be read, because x/epochs throws away the writes of all its hooks
// when one returns an error.
func (k Keeper) AfterEpochEnd(ctx context.Context, epochIdentifier string, epochNumber int64) error {
	var ids []uint64
	rng := collections.NewPrefixedPairRange[string, uint64](epochIdentifier)
	if err := k.EpochPrograms.Walk(ctx, rng, func(key collections.Pair[string, uint64]) (bool, error) {
		ids = append(ids, key.K2())
		return false, nil
	}); err != nil {
		return err
	}
	sdkCtx := sdk.UnwrapSDKContext(ctx)
	t := now(ctx)
	for _, id := range ids {
		cacheCtx, write := sdkCtx.CacheContext()
		if err := k.payEpoch(cacheCtx, id, t, epochNumber); err != nil {
			sdkCtx.Logger().Error(fmt.Sprintf("rewards: program %d: payout of epoch %s %d: %v", id, epochIdentifier, epochNumber, err))
			continue
		}
		write()
	}
	return nil
}

// payEpoch pays one epoch program for the epoch that ended at block time t.
func (k Keeper) payEpoch(ctx context.Context, id uint64, t time.Time, epochNumber int64) error {
	p, err := k.GetProgram(ctx, id)
	if err != nil {
		return err
	}
	if p.Ended {
		return k.EpochPrograms.Remove(ctx, collections.Join(p.EpochIdentifier, p.Id))
	}
	if t.Before(p.StartTime) {
		return nil // not started yet
	}
	if !t.Before(p.EndTime) {
		if err := k.dequeue(ctx, p); err != nil {
			return err
		}
		return k.end(ctx, &p, "end_time")
	}
	if err := k.payout(ctx, &p, sdk.NewAttribute(types.AttributeKeyEpoch, strconv.FormatInt(epochNumber, 10))); err != nil {
		return err
	}
	if p.Remaining.IsZero() {
		if err := k.dequeue(ctx, p); err != nil {
			return err
		}
		return k.end(ctx, &p, "budget_spent")
	}
	return k.Programs.Set(ctx, p.Id, p)
}
