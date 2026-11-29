package keeper

import (
	"context"
	"strconv"

	errorsmod "cosmossdk.io/errors"
	"github.com/IT-Kamianets/blockchain-core/conventions"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/IT-Kamianets/blockchain-rewards/x/rewards/types"
)

type msgServer struct{ Keeper }

// NewMsgServerImpl returns the transaction service of the module.
func NewMsgServerImpl(k Keeper) types.MsgServer { return &msgServer{Keeper: k} }

var _ types.MsgServer = msgServer{}

func (k msgServer) UpdateParams(ctx context.Context, msg *types.MsgUpdateParams) (*types.MsgUpdateParamsResponse, error) {
	bz, err := k.addressCodec.StringToBytes(msg.Authority)
	if err != nil {
		return nil, errorsmod.Wrapf(types.ErrInvalidAddress, "authority: %v", err)
	}
	if string(bz) != string(k.authority) {
		expected, _ := k.addressCodec.BytesToString(k.authority)
		return nil, errorsmod.Wrapf(types.ErrInvalidSigner, "expected %s, got %s", expected, msg.Authority)
	}
	if err := msg.Params.Validate(); err != nil {
		return nil, err
	}
	return &types.MsgUpdateParamsResponse{}, k.Params.Set(ctx, msg.Params)
}

func (k msgServer) CreateProgram(ctx context.Context, msg *types.MsgCreateProgram) (*types.MsgCreateProgramResponse, error) {
	creator, err := k.addressCodec.StringToBytes(msg.Creator)
	if err != nil {
		return nil, errorsmod.Wrapf(types.ErrInvalidAddress, "creator: %v", err)
	}
	if msg.Reporter != "" {
		if _, err := k.addressCodec.StringToBytes(msg.Reporter); err != nil {
			return nil, errorsmod.Wrapf(types.ErrInvalidAddress, "reporter: %v", err)
		}
	}
	if err := types.ValidateSchedule(msg.Name, msg.Budget, msg.AmountPerPayout, msg.StartTime, msg.EndTime, msg.Interval, msg.EpochIdentifier, now(ctx)); err != nil {
		return nil, err
	}
	nextPayout := msg.StartTime
	if msg.EpochIdentifier != "" {
		if !k.HasEpochs() {
			return nil, errorsmod.Wrap(types.ErrInvalidProgram, "this chain does not use x/epochs: use an interval")
		}
		if !k.EpochExists(ctx, msg.EpochIdentifier) {
			return nil, errorsmod.Wrapf(types.ErrInvalidProgram, "the chain has no epoch %q", msg.EpochIdentifier)
		}
		nextPayout = msg.EndTime // queued only to end at end_time; payouts follow the epoch
	}
	if err := k.bank.SendCoinsFromAccountToModule(ctx, creator, types.ModuleName, msg.Budget); err != nil {
		return nil, errorsmod.Wrap(err, "cannot move the budget to the rewards module")
	}
	id, err := k.NextID.Next(ctx)
	if err != nil {
		return nil, err
	}
	p := types.Program{
		Id:              id,
		Creator:         msg.Creator,
		Reporter:        msg.Reporter,
		Name:            msg.Name,
		Remaining:       msg.Budget,
		AmountPerPayout: msg.AmountPerPayout,
		StartTime:       msg.StartTime,
		EndTime:         msg.EndTime,
		Interval:        msg.Interval,
		NextPayout:      nextPayout,
		EpochIdentifier: msg.EpochIdentifier,
	}
	if err := k.Programs.Set(ctx, id, p); err != nil {
		return nil, err
	}
	if err := k.enqueue(ctx, p); err != nil {
		return nil, err
	}
	sdk.UnwrapSDKContext(ctx).EventManager().EmitEvent(sdk.NewEvent(types.EventTypeProgramCreated,
		sdk.NewAttribute(types.AttributeKeyProgram, strconv.FormatUint(id, 10)),
		sdk.NewAttribute(conventions.AttributeKeyCreator, msg.Creator),
		sdk.NewAttribute(conventions.AttributeKeyAmount, msg.Budget.String()),
	))
	return &types.MsgCreateProgramResponse{Id: id}, nil
}

// ownProgram returns an active program the signer created.
func (k msgServer) ownProgram(ctx context.Context, id uint64, creator string) (types.Program, error) {
	p, err := k.GetProgram(ctx, id)
	if err != nil {
		return p, err
	}
	if p.Creator != creator {
		return p, errorsmod.Wrapf(types.ErrUnauthorized, "%s is not the creator of program %d", creator, id)
	}
	if p.Ended {
		return p, errorsmod.Wrapf(types.ErrProgramEnded, "program %d", id)
	}
	return p, nil
}

func (k msgServer) FundProgram(ctx context.Context, msg *types.MsgFundProgram) (*types.MsgFundProgramResponse, error) {
	creator, err := k.addressCodec.StringToBytes(msg.Creator)
	if err != nil {
		return nil, errorsmod.Wrapf(types.ErrInvalidAddress, "creator: %v", err)
	}
	if err := msg.Amount.Validate(); err != nil || msg.Amount.IsZero() {
		return nil, errorsmod.Wrapf(types.ErrInvalidAmount, "amount must be positive coins: %v", err)
	}
	p, err := k.ownProgram(ctx, msg.ProgramId, msg.Creator)
	if err != nil {
		return nil, err
	}
	if err := k.bank.SendCoinsFromAccountToModule(ctx, creator, types.ModuleName, msg.Amount); err != nil {
		return nil, err
	}
	p.Remaining = p.Remaining.Add(msg.Amount...)
	if err := k.Programs.Set(ctx, p.Id, p); err != nil {
		return nil, err
	}
	sdk.UnwrapSDKContext(ctx).EventManager().EmitEvent(sdk.NewEvent(types.EventTypeProgramFunded,
		sdk.NewAttribute(types.AttributeKeyProgram, strconv.FormatUint(p.Id, 10)),
		sdk.NewAttribute(conventions.AttributeKeyAmount, msg.Amount.String()),
	))
	return &types.MsgFundProgramResponse{}, nil
}

func (k msgServer) ReportWeights(ctx context.Context, msg *types.MsgReportWeights) (*types.MsgReportWeightsResponse, error) {
	if _, err := k.addressCodec.StringToBytes(msg.Reporter); err != nil {
		return nil, errorsmod.Wrapf(types.ErrInvalidAddress, "reporter: %v", err)
	}
	p, err := k.GetProgram(ctx, msg.ProgramId)
	if err != nil {
		return nil, err
	}
	if p.ReporterOrCreator() != msg.Reporter {
		return nil, errorsmod.Wrapf(types.ErrUnauthorized, "%s may not report weights for program %d", msg.Reporter, p.Id)
	}
	if err := k.SetWeights(ctx, p.Id, msg.Weights); err != nil {
		return nil, err
	}
	sdk.UnwrapSDKContext(ctx).EventManager().EmitEvent(sdk.NewEvent(types.EventTypeWeightsReported,
		sdk.NewAttribute(types.AttributeKeyProgram, strconv.FormatUint(p.Id, 10)),
		sdk.NewAttribute(types.AttributeKeyRecipients, strconv.Itoa(len(msg.Weights))),
	))
	return &types.MsgReportWeightsResponse{}, nil
}

func (k msgServer) CancelProgram(ctx context.Context, msg *types.MsgCancelProgram) (*types.MsgCancelProgramResponse, error) {
	p, err := k.ownProgram(ctx, msg.ProgramId, msg.Creator)
	if err != nil {
		return nil, err
	}
	refund := p.Remaining
	if err := k.dequeue(ctx, p); err != nil {
		return nil, err
	}
	if err := k.end(ctx, &p, "cancelled"); err != nil {
		return nil, err
	}
	return &types.MsgCancelProgramResponse{Refunded: refund}, nil
}
