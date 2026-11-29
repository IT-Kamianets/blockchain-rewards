package types

import (
	"context"
	"fmt"
	"strings"
	"time"

	"cosmossdk.io/collections"
	errorsmod "cosmossdk.io/errors"
	"github.com/IT-Kamianets/blockchain-core/conventions"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/msgservice"
	epochstypes "github.com/cosmos/cosmos-sdk/x/epochs/types"
)

const (
	// ModuleName is the module name, store key and module account.
	ModuleName = "rewards"
	// StoreKey is the key of the module store.
	StoreKey = ModuleName
	// GovModuleName is the default authority.
	GovModuleName = "gov"
	// DefaultMaxRecipients is the default limit of recipients per program.
	DefaultMaxRecipients = 1000
	// MaxNameLength limits program names.
	MaxNameLength = 128
	// MaxEpochIdentifierLength limits epoch identifiers of programs.
	MaxEpochIdentifierLength = 64
)

// Prefixes of the module store.
var (
	ParamsKey        = collections.NewPrefix(0)
	ProgramsKey      = collections.NewPrefix(1)
	WeightsKey       = collections.NewPrefix(2)
	QueueKey         = collections.NewPrefix(3)
	NextIDKey        = collections.NewPrefix(4)
	EpochProgramsKey = collections.NewPrefix(5)
)

// Event types, named with the framework conventions.
var (
	EventTypeProgramCreated  = conventions.MustEventType(ModuleName, "program_created")
	EventTypeProgramFunded   = conventions.MustEventType(ModuleName, "program_funded")
	EventTypeWeightsReported = conventions.MustEventType(ModuleName, "weights_reported")
	EventTypePayout          = conventions.MustEventType(ModuleName, "payout")
	EventTypeProgramEnded    = conventions.MustEventType(ModuleName, "program_ended")
)

// Event attribute keys of this module.
const (
	AttributeKeyProgram    = "program"
	AttributeKeyRecipients = "recipients"
	AttributeKeyRefund     = "refund"
	AttributeKeyReason     = "reason"
	// AttributeKeyEpoch is the number of the epoch that ended, on payouts of
	// epoch programs.
	AttributeKeyEpoch = "epoch"
)

// Errors. Codes never change.
var (
	ErrInvalidSigner   = errorsmod.Register(ModuleName, 1100, "expected the module authority as signer")
	ErrInvalidAddress  = errorsmod.Register(ModuleName, 1101, "invalid address")
	ErrInvalidProgram  = errorsmod.Register(ModuleName, 1102, "invalid program")
	ErrProgramNotFound = errorsmod.Register(ModuleName, 1103, "program not found")
	ErrUnauthorized    = errorsmod.Register(ModuleName, 1104, "not allowed for this program")
	ErrProgramEnded    = errorsmod.Register(ModuleName, 1105, "program has ended")
	ErrInvalidWeights  = errorsmod.Register(ModuleName, 1106, "invalid weights")
	ErrInvalidParams   = errorsmod.Register(ModuleName, 1107, "invalid params")
	ErrInvalidAmount   = errorsmod.Register(ModuleName, 1108, "invalid amount")
)

// IsErr reports whether err is, or wraps, target.
func IsErr(err, target error) bool { return errorsmod.IsOf(err, target) }

// DefaultParams returns the default parameters.
func DefaultParams() Params { return Params{MaxRecipients: DefaultMaxRecipients} }

// Validate checks the parameters.
func (p Params) Validate() error {
	if p.MaxRecipients == 0 || p.MaxRecipients > 10_000 {
		return errorsmod.Wrap(ErrInvalidParams, "max_recipients must be from 1 to 10000")
	}
	return nil
}

// ValidateCadence checks how often a program pays: every interval of at least
// one second, or, with an epoch identifier, at the end of each epoch with a
// zero interval.
func ValidateCadence(interval time.Duration, epochIdentifier string) error {
	if epochIdentifier == "" {
		if interval < time.Second {
			return errorsmod.Wrap(ErrInvalidProgram, "interval must be at least one second")
		}
		return nil
	}
	if len(epochIdentifier) > MaxEpochIdentifierLength {
		return errorsmod.Wrapf(ErrInvalidProgram, "epoch identifier is longer than %d bytes", MaxEpochIdentifierLength)
	}
	if strings.TrimSpace(epochIdentifier) != epochIdentifier {
		return errorsmod.Wrapf(ErrInvalidProgram, "epoch identifier %q has surrounding spaces", epochIdentifier)
	}
	if interval != 0 {
		return errorsmod.Wrap(ErrInvalidProgram, "an epoch program pays at each epoch end: interval must be zero")
	}
	return nil
}

// ValidateSchedule checks the budget, payout amount and times of a new
// program. now is the block time. An empty epochIdentifier is a time schedule
// with interval; otherwise payouts follow that epoch and interval must be zero.
func ValidateSchedule(name string, budget, perPayout sdk.Coins, start, end time.Time, interval time.Duration, epochIdentifier string, now time.Time) error {
	if len(name) > MaxNameLength {
		return errorsmod.Wrapf(ErrInvalidProgram, "name is longer than %d bytes", MaxNameLength)
	}
	if err := budget.Validate(); err != nil || budget.IsZero() {
		return errorsmod.Wrapf(ErrInvalidAmount, "budget must be positive coins: %v", err)
	}
	if err := perPayout.Validate(); err != nil || perPayout.IsZero() {
		return errorsmod.Wrapf(ErrInvalidAmount, "amount per payout must be positive coins: %v", err)
	}
	for _, c := range perPayout {
		if !budget.AmountOf(c.Denom).IsPositive() {
			return errorsmod.Wrapf(ErrInvalidAmount, "the budget has no %s to pay out", c.Denom)
		}
	}
	if err := ValidateCadence(interval, epochIdentifier); err != nil {
		return err
	}
	if start.Before(now) {
		return errorsmod.Wrapf(ErrInvalidProgram, "start %s is before the block time %s", start.UTC(), now.UTC())
	}
	if !end.After(start) {
		return errorsmod.Wrap(ErrInvalidProgram, "end must be after start")
	}
	return nil
}

// ValidateWeights checks a list of weights: valid unique addresses, positive
// weights, at most max entries.
func ValidateWeights(ws []Weight, max uint32) error {
	if uint32(len(ws)) > max {
		return errorsmod.Wrapf(ErrInvalidWeights, "%d recipients, at most %d", len(ws), max)
	}
	seen := make(map[string]struct{}, len(ws))
	for _, w := range ws {
		if _, err := sdk.AccAddressFromBech32(w.Address); err != nil {
			return errorsmod.Wrapf(ErrInvalidAddress, "recipient %q: %v", w.Address, err)
		}
		if w.Weight == 0 {
			return errorsmod.Wrapf(ErrInvalidWeights, "weight of %s is zero", w.Address)
		}
		if _, dup := seen[w.Address]; dup {
			return errorsmod.Wrapf(ErrInvalidWeights, "%s is listed twice", w.Address)
		}
		seen[w.Address] = struct{}{}
	}
	return nil
}

// DefaultGenesis is the genesis state with default params and no programs.
func DefaultGenesis() *GenesisState {
	return &GenesisState{Params: DefaultParams(), Programs: []Program{}, Weights: []ProgramWeights{}, NextProgramId: 1}
}

// Validate checks a genesis state.
func (gs GenesisState) Validate() error {
	if err := gs.Params.Validate(); err != nil {
		return err
	}
	if gs.NextProgramId == 0 {
		return fmt.Errorf("next_program_id must be at least 1")
	}
	ids := map[uint64]struct{}{}
	for _, p := range gs.Programs {
		if p.Id == 0 || p.Id >= gs.NextProgramId {
			return fmt.Errorf("program id %d must be from 1 to next_program_id - 1", p.Id)
		}
		if _, dup := ids[p.Id]; dup {
			return fmt.Errorf("program %d is listed twice", p.Id)
		}
		ids[p.Id] = struct{}{}
		if _, err := sdk.AccAddressFromBech32(p.Creator); err != nil {
			return fmt.Errorf("program %d: creator: %w", p.Id, err)
		}
		if err := p.Remaining.Validate(); err != nil {
			return fmt.Errorf("program %d: remaining: %w", p.Id, err)
		}
		if err := p.AmountPerPayout.Validate(); err != nil {
			return fmt.Errorf("program %d: amount per payout: %w", p.Id, err)
		}
		if err := ValidateCadence(p.Interval, p.EpochIdentifier); err != nil {
			return fmt.Errorf("program %d: %w", p.Id, err)
		}
		if !p.EndTime.After(p.StartTime) {
			return fmt.Errorf("program %d: invalid schedule: end must be after start", p.Id)
		}
		if p.EpochIdentifier != "" && !p.Ended && !p.NextPayout.Equal(p.EndTime) {
			return fmt.Errorf("program %d: next_payout of an epoch program must be its end_time", p.Id)
		}
	}
	for _, pw := range gs.Weights {
		if _, ok := ids[pw.ProgramId]; !ok {
			return fmt.Errorf("weights of unknown program %d", pw.ProgramId)
		}
		if err := ValidateWeights(pw.Weights, gs.Params.MaxRecipients); err != nil {
			return fmt.Errorf("program %d: %w", pw.ProgramId, err)
		}
	}
	return nil
}

// ReporterOrCreator returns who may report weights.
func (p Program) ReporterOrCreator() string {
	if p.Reporter != "" {
		return p.Reporter
	}
	return p.Creator
}

// RegisterInterfaces registers the messages.
func RegisterInterfaces(registrar codectypes.InterfaceRegistry) {
	registrar.RegisterImplementations((*sdk.Msg)(nil),
		&MsgUpdateParams{}, &MsgCreateProgram{}, &MsgFundProgram{}, &MsgReportWeights{}, &MsgCancelProgram{})
	msgservice.RegisterMsgServiceDesc(registrar, &_Msg_serviceDesc)
}

// BankKeeper is the part of the bank keeper the module uses.
type BankKeeper interface {
	SendCoinsFromAccountToModule(ctx context.Context, senderAddr sdk.AccAddress, recipientModule string, amt sdk.Coins) error
	SendCoinsFromModuleToAccount(ctx context.Context, senderModule string, recipientAddr sdk.AccAddress, amt sdk.Coins) error
	BlockedAddr(addr sdk.AccAddress) bool
	SpendableCoins(ctx context.Context, addr sdk.AccAddress) sdk.Coins
}

// EpochsKeeper is the part of the x/epochs keeper the module uses to check
// that the epoch of a new program exists. Chains without x/epochs leave it
// out; programs on epochs are refused there.
type EpochsKeeper interface {
	GetEpochInfo(ctx sdk.Context, identifier string) (epochstypes.EpochInfo, error)
}

// AuthKeeper is the part of the account keeper the simulation uses.
type AuthKeeper interface {
	GetAccount(ctx context.Context, addr sdk.AccAddress) sdk.AccountI
}
