// Package keeper holds the reward programs and pays them out.
package keeper

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"cosmossdk.io/collections"
	"cosmossdk.io/core/address"
	corestore "cosmossdk.io/core/store"
	errorsmod "cosmossdk.io/errors"
	"cosmossdk.io/math"
	"github.com/IT-Kamianets/blockchain-core/conventions"
	"github.com/cosmos/cosmos-sdk/codec"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/IT-Kamianets/blockchain-rewards/x/rewards/types"
)

// Keeper stores programs, their weights and the payout queue.
type Keeper struct {
	cdc          codec.BinaryCodec
	addressCodec address.Codec
	authority    []byte
	bank         types.BankKeeper
	epochs       types.EpochsKeeper // nil on chains without x/epochs

	Schema   collections.Schema
	Params   collections.Item[types.Params]
	NextID   collections.Sequence
	Programs collections.Map[uint64, types.Program]
	// Weights of each program: (program, recipient) -> weight.
	Weights collections.Map[collections.Pair[uint64, string], uint64]
	// Queue of due payouts: (next payout unix nanoseconds, program). Epoch
	// programs are queued at their end time, where they end.
	Queue collections.KeySet[collections.Pair[int64, uint64]]
	// EpochPrograms are the active programs that pay on epochs:
	// (epoch identifier, program).
	EpochPrograms collections.KeySet[collections.Pair[string, uint64]]
}

// Option configures a keeper.
type Option func(*Keeper)

// WithEpochsKeeper lets programs pay on the epochs of the chain's x/epochs
// module. The chain must also register the keeper's EpochHooks with x/epochs
// (depinject does both).
func WithEpochsKeeper(ek types.EpochsKeeper) Option {
	return func(k *Keeper) { k.epochs = ek }
}

// NewKeeper creates the keeper. It panics on an invalid authority.
func NewKeeper(storeService corestore.KVStoreService, cdc codec.BinaryCodec, addressCodec address.Codec, authority []byte, bank types.BankKeeper, opts ...Option) Keeper {
	if _, err := addressCodec.BytesToString(authority); err != nil {
		panic(fmt.Sprintf("rewards: invalid authority %x: %s", authority, err))
	}
	sb := collections.NewSchemaBuilder(storeService)
	k := Keeper{
		cdc:          cdc,
		addressCodec: addressCodec,
		authority:    authority,
		bank:         bank,
		Params:       collections.NewItem(sb, types.ParamsKey, "params", codec.CollValue[types.Params](cdc)),
		NextID:       collections.NewSequence(sb, types.NextIDKey, "next_id"),
		Programs:     collections.NewMap(sb, types.ProgramsKey, "programs", collections.Uint64Key, codec.CollValue[types.Program](cdc)),
		Weights: collections.NewMap(sb, types.WeightsKey, "weights",
			collections.PairKeyCodec(collections.Uint64Key, collections.StringKey), collections.Uint64Value),
		Queue: collections.NewKeySet(sb, types.QueueKey, "queue", collections.PairKeyCodec(collections.Int64Key, collections.Uint64Key)),
		EpochPrograms: collections.NewKeySet(sb, types.EpochProgramsKey, "epoch_programs",
			collections.PairKeyCodec(collections.StringKey, collections.Uint64Key)),
	}
	for _, opt := range opts {
		opt(&k)
	}
	schema, err := sb.Build()
	if err != nil {
		panic(err)
	}
	k.Schema = schema
	return k
}

// GetAuthority returns the address that may change the params.
func (k Keeper) GetAuthority() []byte { return k.authority }

func now(ctx context.Context) time.Time {
	sdkCtx := sdk.UnwrapSDKContext(ctx)
	if t := sdkCtx.HeaderInfo().Time; !t.IsZero() {
		return t
	}
	return sdkCtx.BlockTime()
}

// GetProgram returns a program or ErrProgramNotFound.
func (k Keeper) GetProgram(ctx context.Context, id uint64) (types.Program, error) {
	p, err := k.Programs.Get(ctx, id)
	if errors.Is(err, collections.ErrNotFound) {
		return p, errorsmod.Wrapf(types.ErrProgramNotFound, "program %d", id)
	}
	return p, err
}

// SetWeights replaces the weights of a program. Other modules call it to
// report activity; messages from the reporter call it too. It checks the
// recipients against max_recipients and the bank's blocked addresses.
func (k Keeper) SetWeights(ctx context.Context, programID uint64, weights []types.Weight) error {
	p, err := k.GetProgram(ctx, programID)
	if err != nil {
		return err
	}
	if p.Ended {
		return errorsmod.Wrapf(types.ErrProgramEnded, "program %d", programID)
	}
	params, err := k.Params.Get(ctx)
	if err != nil {
		return err
	}
	if err := types.ValidateWeights(weights, params.MaxRecipients); err != nil {
		return err
	}
	for _, w := range weights {
		addr, err := k.addressCodec.StringToBytes(w.Address)
		if err != nil {
			return errorsmod.Wrapf(types.ErrInvalidAddress, "recipient %s: %v", w.Address, err)
		}
		if k.bank.BlockedAddr(addr) {
			return errorsmod.Wrapf(types.ErrInvalidWeights, "%s may not receive funds", w.Address)
		}
	}
	if err := k.clearWeights(ctx, programID); err != nil {
		return err
	}
	for _, w := range weights {
		if err := k.Weights.Set(ctx, collections.Join(programID, w.Address), w.Weight); err != nil {
			return err
		}
	}
	return nil
}

func (k Keeper) clearWeights(ctx context.Context, programID uint64) error {
	var keys []collections.Pair[uint64, string]
	rng := collections.NewPrefixedPairRange[uint64, string](programID)
	if err := k.Weights.Walk(ctx, rng, func(key collections.Pair[uint64, string], _ uint64) (bool, error) {
		keys = append(keys, key)
		return false, nil
	}); err != nil {
		return err
	}
	for _, key := range keys {
		if err := k.Weights.Remove(ctx, key); err != nil {
			return err
		}
	}
	return nil
}

// ProgramWeights returns the weights of a program in address order.
func (k Keeper) ProgramWeights(ctx context.Context, programID uint64) ([]types.Weight, error) {
	out := []types.Weight{}
	rng := collections.NewPrefixedPairRange[uint64, string](programID)
	err := k.Weights.Walk(ctx, rng, func(key collections.Pair[uint64, string], w uint64) (bool, error) {
		out = append(out, types.Weight{Address: key.K2(), Weight: w})
		return false, nil
	})
	return out, err
}

// enqueue puts an active program in the payout queue and, for an epoch
// program, in the index of its epoch.
func (k Keeper) enqueue(ctx context.Context, p types.Program) error {
	if p.EpochIdentifier != "" {
		if err := k.EpochPrograms.Set(ctx, collections.Join(p.EpochIdentifier, p.Id)); err != nil {
			return err
		}
	}
	return k.Queue.Set(ctx, collections.Join(p.NextPayout.UnixNano(), p.Id))
}

func (k Keeper) dequeue(ctx context.Context, p types.Program) error {
	if p.EpochIdentifier != "" {
		if err := k.EpochPrograms.Remove(ctx, collections.Join(p.EpochIdentifier, p.Id)); err != nil {
			return err
		}
	}
	return k.Queue.Remove(ctx, collections.Join(p.NextPayout.UnixNano(), p.Id))
}

// HasEpochs reports whether programs may pay on epochs: the keeper was given
// the x/epochs keeper.
func (k Keeper) HasEpochs() bool { return k.epochs != nil }

// EpochExists reports whether the chain's x/epochs module has an epoch with
// this identifier. It is false on chains without x/epochs.
func (k Keeper) EpochExists(ctx context.Context, identifier string) bool {
	if k.epochs == nil {
		return false
	}
	_, err := k.epochs.GetEpochInfo(sdk.UnwrapSDKContext(ctx), identifier)
	return err == nil
}

// EndBlocker pays every program whose payout is due and ends programs that
// reached their end time or ran out of budget.
func (k Keeper) EndBlocker(ctx context.Context) error {
	t := now(ctx)
	var due []uint64
	rng := new(collections.Range[collections.Pair[int64, uint64]]).EndInclusive(collections.Join(t.UnixNano(), uint64(1<<63)))
	if err := k.Queue.Walk(ctx, rng, func(key collections.Pair[int64, uint64]) (bool, error) {
		due = append(due, key.K2())
		return false, nil
	}); err != nil {
		return err
	}
	for _, id := range due {
		if err := k.process(ctx, id, t); err != nil {
			return fmt.Errorf("rewards: program %d: %w", id, err)
		}
	}
	return nil
}

// process pays one due program and schedules its next payout or ends it.
func (k Keeper) process(ctx context.Context, id uint64, t time.Time) error {
	p, err := k.GetProgram(ctx, id)
	if err != nil {
		return err
	}
	if err := k.dequeue(ctx, p); err != nil {
		return err
	}
	// Epoch programs are queued only at their end time: they pay in AfterEpochEnd.
	if !t.Before(p.EndTime) || p.EpochIdentifier != "" {
		return k.end(ctx, &p, "end_time")
	}
	if err := k.payout(ctx, &p); err != nil {
		return err
	}
	if p.Remaining.IsZero() {
		return k.end(ctx, &p, "budget_spent")
	}
	// Catch up without paying twice: the next payout is the first slot after now.
	for !p.NextPayout.After(t) {
		p.NextPayout = p.NextPayout.Add(p.Interval)
	}
	if !p.NextPayout.Before(p.EndTime) {
		p.NextPayout = p.EndTime
	}
	if err := k.Programs.Set(ctx, p.Id, p); err != nil {
		return err
	}
	return k.enqueue(ctx, p)
}

// payout splits min(amount_per_payout, remaining) by weight. Shares are
// rounded down; the rest stays in the budget. extra attributes go on the
// payout event.
func (k Keeper) payout(ctx context.Context, p *types.Program, extra ...sdk.Attribute) error {
	weights, err := k.ProgramWeights(ctx, p.Id)
	if err != nil {
		return err
	}
	if len(weights) == 0 {
		return nil // paused: nothing to pay until weights are reported
	}
	total := math.ZeroInt()
	for _, w := range weights {
		total = total.Add(math.NewIntFromUint64(w.Weight))
	}
	amount := sdk.NewCoins()
	for _, c := range p.AmountPerPayout {
		amount = amount.Add(sdk.NewCoin(c.Denom, math.MinInt(c.Amount, p.Remaining.AmountOf(c.Denom))))
	}
	paid := sdk.NewCoins()
	recipients := 0
	for _, w := range weights {
		share := sdk.NewCoins()
		for _, c := range amount {
			v := c.Amount.Mul(math.NewIntFromUint64(w.Weight)).Quo(total)
			if v.IsPositive() {
				share = share.Add(sdk.NewCoin(c.Denom, v))
			}
		}
		if share.IsZero() {
			continue
		}
		addr, err := k.addressCodec.StringToBytes(w.Address)
		if err != nil || k.bank.BlockedAddr(addr) {
			continue // became blocked after it was reported: its share stays in the budget
		}
		if err := k.bank.SendCoinsFromModuleToAccount(ctx, types.ModuleName, addr, share); err != nil {
			return err
		}
		paid = paid.Add(share...)
		recipients++
	}
	p.Remaining = p.Remaining.Sub(paid...)
	p.Payouts++
	attrs := append([]sdk.Attribute{
		sdk.NewAttribute(types.AttributeKeyProgram, strconv.FormatUint(p.Id, 10)),
		sdk.NewAttribute(conventions.AttributeKeyAmount, paid.String()),
		sdk.NewAttribute(types.AttributeKeyRecipients, strconv.Itoa(recipients)),
	}, extra...)
	sdk.UnwrapSDKContext(ctx).EventManager().EmitEvent(sdk.NewEvent(types.EventTypePayout, attrs...))
	return nil
}

// end marks a program ended and returns the rest of its budget to the creator.
func (k Keeper) end(ctx context.Context, p *types.Program, reason string) error {
	refund := p.Remaining
	if !refund.IsZero() {
		creator, err := k.addressCodec.StringToBytes(p.Creator)
		if err != nil {
			return err
		}
		if err := k.bank.SendCoinsFromModuleToAccount(ctx, types.ModuleName, creator, refund); err != nil {
			return err
		}
	}
	p.Remaining = sdk.NewCoins()
	p.Ended = true
	if err := k.Programs.Set(ctx, p.Id, *p); err != nil {
		return err
	}
	if err := k.clearWeights(ctx, p.Id); err != nil {
		return err
	}
	sdk.UnwrapSDKContext(ctx).EventManager().EmitEvent(sdk.NewEvent(types.EventTypeProgramEnded,
		sdk.NewAttribute(types.AttributeKeyProgram, strconv.FormatUint(p.Id, 10)),
		sdk.NewAttribute(types.AttributeKeyRefund, refund.String()),
		sdk.NewAttribute(types.AttributeKeyReason, reason),
	))
	return nil
}

// InitGenesis stores a genesis state and rebuilds the payout queue.
func (k Keeper) InitGenesis(ctx context.Context, gs types.GenesisState) error {
	if err := k.Params.Set(ctx, gs.Params); err != nil {
		return err
	}
	if err := k.NextID.Set(ctx, gs.NextProgramId); err != nil {
		return err
	}
	for _, p := range gs.Programs {
		if err := k.Programs.Set(ctx, p.Id, p); err != nil {
			return err
		}
		if !p.Ended {
			if err := k.enqueue(ctx, p); err != nil {
				return err
			}
		}
	}
	for _, pw := range gs.Weights {
		for _, w := range pw.Weights {
			if err := k.Weights.Set(ctx, collections.Join(pw.ProgramId, w.Address), w.Weight); err != nil {
				return err
			}
		}
	}
	return nil
}

// ExportGenesis returns the whole state.
func (k Keeper) ExportGenesis(ctx context.Context) (*types.GenesisState, error) {
	params, err := k.Params.Get(ctx)
	if err != nil {
		return nil, err
	}
	next, err := k.NextID.Peek(ctx)
	if err != nil {
		return nil, err
	}
	gs := &types.GenesisState{Params: params, Programs: []types.Program{}, Weights: []types.ProgramWeights{}, NextProgramId: next}
	err = k.Programs.Walk(ctx, nil, func(id uint64, p types.Program) (bool, error) {
		gs.Programs = append(gs.Programs, p)
		ws, err := k.ProgramWeights(ctx, id)
		if err != nil {
			return true, err
		}
		if len(ws) > 0 {
			gs.Weights = append(gs.Weights, types.ProgramWeights{ProgramId: id, Weights: ws})
		}
		return false, nil
	})
	if err != nil {
		return nil, err
	}
	return gs, nil
}
