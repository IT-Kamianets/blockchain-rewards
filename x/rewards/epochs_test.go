package rewards_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	epochsmodulev1 "cosmossdk.io/api/cosmos/epochs/module/v1"
	"cosmossdk.io/collections"
	"cosmossdk.io/core/appmodule"
	"cosmossdk.io/depinject"
	"cosmossdk.io/log/v2"
	"cosmossdk.io/math"
	"github.com/cosmos/cosmos-sdk/runtime"
	"github.com/cosmos/cosmos-sdk/testutil/network"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	_ "github.com/cosmos/cosmos-sdk/x/epochs" // registers x/epochs for app wiring
	epochstypes "github.com/cosmos/cosmos-sdk/x/epochs/types"

	"github.com/IT-Kamianets/blockchain-testing/chaintest"

	"github.com/IT-Kamianets/blockchain-rewards/x/rewards/keeper"
	rewards "github.com/IT-Kamianets/blockchain-rewards/x/rewards/module"
	"github.com/IT-Kamianets/blockchain-rewards/x/rewards/types"
)

// fakeEpochs stands in for the x/epochs keeper: it only knows identifiers.
type fakeEpochs map[string]bool

func (f fakeEpochs) GetEpochInfo(_ sdk.Context, id string) (epochstypes.EpochInfo, error) {
	if !f[id] {
		return epochstypes.EpochInfo{}, errors.New("not found")
	}
	return epochstypes.EpochInfo{Identifier: id, Duration: time.Hour}, nil
}

// setupEpochs is setup on a chain whose x/epochs has the given epochs.
func setupEpochs(t testing.TB, ids ...string) *env {
	ek := fakeEpochs{}
	for _, id := range ids {
		ek[id] = true
	}
	var k keeper.Keeper
	app := chaintest.NewApp(t, chaintest.Options{
		Spec:           "testdata/chain.yaml",
		StoreKeys:      []string{types.StoreKey},
		ModuleAccounts: map[string][]string{types.ModuleName: nil},
		Codecs:         []module.AppModuleBasic{rewards.AppModule{}},
		Modules: func(a *chaintest.App) map[string]appmodule.AppModule {
			k = keeper.NewKeeper(a.StoreService(types.StoreKey), a.Codec, a.AddressCodec, a.AuthorityBytes(), a.BankKeeper, keeper.WithEpochsKeeper(ek))
			return map[string]appmodule.AppModule{types.ModuleName: rewards.NewAppModule(a.Codec, k, a.AccountKeeper, a.BankKeeper)}
		},
	})
	return &env{
		App: app, k: k, q: types.NewQueryClient(app.QueryConn()),
		alice: app.Address(app.Account("alice")), bob: app.Address(app.Account("bob")), carol: app.Address(app.Account("carol")),
		aliceAcc: app.Account("alice"), carolAcc: app.Account("carol"),
	}
}

func (e *env) createOnEpoch(t *testing.T, epoch string, budget, per int64, startIn, length time.Duration) uint64 {
	t.Helper()
	start := e.Ctx().BlockTime().Add(startIn)
	res := e.MustDeliver(&types.MsgCreateProgram{
		Creator: e.alice, Name: "weekly", Budget: coins(budget), AmountPerPayout: coins(per),
		StartTime: start, EndTime: start.Add(length), EpochIdentifier: epoch,
	})
	var out types.MsgCreateProgramResponse
	e.Unpack(res, &out)
	return out.Id
}

func (e *env) epochEnds(t *testing.T, epoch string, number int64) {
	t.Helper()
	if err := e.k.EpochHooks().AfterEpochEnd(e.Context(), epoch, number); err != nil {
		t.Fatal(err)
	}
}

func (e *env) inEpochIndex(epoch string, id uint64) bool {
	ok, _ := e.k.EpochPrograms.Has(e.Context(), collections.Join(epoch, id))
	return ok
}

func TestEpochProgramPaysWhenItsEpochEnds(t *testing.T) {
	e := setupEpochs(t, "day", "week")
	id := e.createOnEpoch(t, "week", 1000, 100, 0, time.Hour)
	p := e.program(t, id)
	if p.EpochIdentifier != "week" || p.Interval != 0 || !p.NextPayout.Equal(p.EndTime) || !e.inEpochIndex("week", id) {
		t.Fatalf("epoch program stored as %+v", p)
	}
	e.MustDeliver(&types.MsgReportWeights{Reporter: e.alice, ProgramId: id, Weights: []types.Weight{{Address: e.bob, Weight: 3}, {Address: e.carol, Weight: 1}}})
	bob0, carol0 := e.bal(e.bob), e.bal(e.carol)

	// Blocks alone pay nothing: the time queue only ends the program.
	for i := 0; i < 5; i++ {
		e.NextBlock()
	}
	if p := e.program(t, id); p.Payouts != 0 {
		t.Fatalf("paid without an epoch end: %+v", p)
	}
	// Another epoch does not pay this program.
	e.epochEnds(t, "day", 7)
	if p := e.program(t, id); p.Payouts != 0 {
		t.Fatalf("paid on the wrong epoch: %+v", p)
	}

	e.epochEnds(t, "week", 1)
	if got := e.bal(e.bob).Sub(bob0); !got.Equal(math.NewInt(75)) {
		t.Fatalf("bob got %s, want 75", got)
	}
	if got := e.bal(e.carol).Sub(carol0); !got.Equal(math.NewInt(25)) {
		t.Fatalf("carol got %s, want 25", got)
	}
	found := false
	for _, ev := range e.Ctx().EventManager().Events() {
		if ev.Type != types.EventTypePayout {
			continue
		}
		for _, a := range ev.Attributes {
			if a.Key == types.AttributeKeyEpoch && a.Value == "1" {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("the payout event names the epoch")
	}
	e.epochEnds(t, "week", 2)
	if p := e.program(t, id); p.Payouts != 2 || !p.Remaining.Equal(coins(800)) || p.Ended {
		t.Fatalf("after two epochs %+v", p)
	}
}

func TestEpochProgramWaitsForItsStartAndEndsAtItsEndTime(t *testing.T) {
	e := setupEpochs(t, "week")
	alice0 := e.bal(e.alice)
	id := e.createOnEpoch(t, "week", 1000, 100, time.Minute, time.Minute)
	e.MustDeliver(&types.MsgReportWeights{Reporter: e.alice, ProgramId: id, Weights: []types.Weight{{Address: e.bob, Weight: 1}}})

	e.epochEnds(t, "week", 1) // before the start
	if p := e.program(t, id); p.Payouts != 0 {
		t.Fatalf("paid before the start: %+v", p)
	}
	for !e.Ctx().BlockTime().After(e.program(t, id).StartTime) {
		e.NextBlock()
	}
	e.epochEnds(t, "week", 2)
	if p := e.program(t, id); p.Payouts != 1 {
		t.Fatalf("did not pay after the start: %+v", p)
	}
	// The end blocker ends it at end_time with no epoch end needed.
	for e.Ctx().BlockTime().Before(e.program(t, id).EndTime) {
		e.NextBlock()
	}
	e.NextBlock()
	p := e.program(t, id)
	if !p.Ended || !p.Remaining.IsZero() || e.inEpochIndex("week", id) {
		t.Fatalf("program after end_time %+v", p)
	}
	if got := alice0.Sub(e.bal(e.alice)); !got.Equal(math.NewInt(100)) {
		t.Fatalf("alice should be down the one payout, is down %s", got)
	}
	e.epochEnds(t, "week", 3)
	if p := e.program(t, id); p.Payouts != 1 {
		t.Fatalf("an ended program paid: %+v", p)
	}
}

func TestEpochProgramEndsWhenTheBudgetIsSpentAndOnCancel(t *testing.T) {
	e := setupEpochs(t, "day")
	id := e.createOnEpoch(t, "day", 250, 100, 0, 24*time.Hour)
	e.MustDeliver(&types.MsgReportWeights{Reporter: e.alice, ProgramId: id, Weights: []types.Weight{{Address: e.bob, Weight: 1}}})
	bob0 := e.bal(e.bob)
	for n := int64(1); n <= 4; n++ {
		e.epochEnds(t, "day", n)
	}
	p := e.program(t, id)
	if !p.Ended || p.Payouts != 3 || !e.bal(e.bob).Sub(bob0).Equal(math.NewInt(250)) || e.inEpochIndex("day", id) {
		t.Fatalf("100 + 100 + 50, then end: %+v, bob got %s", p, e.bal(e.bob).Sub(bob0))
	}
	if has, _ := e.k.Queue.Has(e.Context(), collections.Join(p.EndTime.UnixNano(), id)); has {
		t.Fatal("an ended epoch program stays in the time queue")
	}

	id = e.createOnEpoch(t, "day", 300, 100, 0, 24*time.Hour)
	e.MustDeliver(&types.MsgCancelProgram{Creator: e.alice, ProgramId: id})
	if e.inEpochIndex("day", id) {
		t.Fatal("a cancelled program stays on its epoch")
	}
	e.NextBlock()
}

func TestEpochProgramValidation(t *testing.T) {
	e := setupEpochs(t, "week")
	now := e.Ctx().BlockTime()
	base := types.MsgCreateProgram{Creator: e.alice, Budget: coins(100), AmountPerPayout: coins(10), StartTime: now, EndTime: now.Add(time.Hour), EpochIdentifier: "week"}
	cases := map[string]func(m *types.MsgCreateProgram){
		"unknown epoch":        func(m *types.MsgCreateProgram) { m.EpochIdentifier = "fortnight" },
		"interval with epoch":  func(m *types.MsgCreateProgram) { m.Interval = time.Hour },
		"long epoch":           func(m *types.MsgCreateProgram) { m.EpochIdentifier = string(make([]byte, 65)) },
		"spaces in epoch":      func(m *types.MsgCreateProgram) { m.EpochIdentifier = " week" },
		"no interval no epoch": func(m *types.MsgCreateProgram) { m.EpochIdentifier = "" },
	}
	for name, mutate := range cases {
		m := base
		mutate(&m)
		if _, err := e.Deliver(&m); !types.IsErr(err, types.ErrInvalidProgram) {
			t.Errorf("%s: expected an invalid program, got %v", name, err)
		}
	}
	e.MustDeliver(&base)

	// A chain without x/epochs refuses epoch programs and keeps time programs.
	plain := setup(t)
	m := base
	m.Creator = plain.alice
	_, err := plain.Deliver(&m)
	wantErr(t, err, types.ErrInvalidProgram)
	if plain.k.HasEpochs() || plain.k.EpochExists(plain.Context(), "week") {
		t.Fatal("no epochs keeper, no epochs")
	}
	plain.create(t, 100, 10, 10*time.Second, time.Minute)
}

func TestEpochGenesisValidation(t *testing.T) {
	alice := sdk.AccAddress([]byte("alice_______________")).String()
	start := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	p := types.Program{Id: 1, Creator: alice, Remaining: coins(10), AmountPerPayout: coins(1),
		StartTime: start, EndTime: start.Add(time.Hour), NextPayout: start.Add(time.Hour), EpochIdentifier: "day"}
	gs := types.GenesisState{Params: types.DefaultParams(), Programs: []types.Program{p}, NextProgramId: 2}
	if err := gs.Validate(); err != nil {
		t.Fatal(err)
	}
	bad := p
	bad.Interval = time.Second
	gs.Programs = []types.Program{bad}
	if gs.Validate() == nil {
		t.Fatal("an epoch program with an interval passed")
	}
	bad = p
	bad.NextPayout = start
	gs.Programs = []types.Program{bad}
	if gs.Validate() == nil {
		t.Fatal("an epoch program not queued at its end passed")
	}
}

func TestEpochGenesisKeepsTheIndex(t *testing.T) {
	build := func(t testing.TB) *chaintest.App { return setupEpochs(t, "week").App }
	fill := func(app *chaintest.App) {
		start := app.Ctx().BlockTime()
		alice := app.Address(app.Account("alice"))
		app.MustDeliver(&types.MsgCreateProgram{Creator: alice, Budget: coins(1000), AmountPerPayout: coins(100), StartTime: start, EndTime: start.Add(time.Hour), EpochIdentifier: "week"})
		app.MustDeliver(&types.MsgReportWeights{Reporter: alice, ProgramId: 1, Weights: []types.Weight{{Address: app.Address(app.Account("bob")), Weight: 1}}})
	}
	chaintest.GenesisRoundTrip(t, build, fill)

	first := setupEpochs(t, "week")
	fill(first.App)
	second := setupEpochs(t, "week")
	second.InitGenesis(first.ExportGenesis())
	if !second.inEpochIndex("week", 1) {
		t.Fatal("the epoch index is rebuilt from genesis")
	}
	bob0 := second.bal(second.bob)
	second.epochEnds(t, "week", 1)
	if got := second.bal(second.bob).Sub(bob0); !got.Equal(math.NewInt(100)) {
		t.Fatalf("imported epoch program paid %s", got)
	}
}

// TestDepinjectFindsTheEpochsKeeper builds an app from an app config with and
// without x/epochs: the rewards keeper gets the epochs keeper only when the
// chain has it.
func TestDepinjectFindsTheEpochsKeeper(t *testing.T) {
	for _, withEpochs := range []bool{true, false} {
		mods := []chaintest.ExtraModule{{Name: types.ModuleName, Config: &types.Module{}}}
		if withEpochs {
			mods = append([]chaintest.ExtraModule{{Name: epochstypes.ModuleName, Config: &epochsmodulev1.Module{}}}, mods...)
		}
		var (
			builder *runtime.AppBuilder
			k       keeper.Keeper
		)
		cfg := chaintest.AppConfig(chaintest.AppConfigOptions{Prefix: "demo", Modules: mods})
		if err := depinject.Inject(depinject.Configs(cfg, depinject.Supply(log.NewNopLogger())), &builder, &k); err != nil {
			t.Fatalf("with epochs %v: %v", withEpochs, err)
		}
		if k.HasEpochs() != withEpochs {
			t.Fatalf("with epochs %v: keeper has epochs %v", withEpochs, k.HasEpochs())
		}
	}
}

// TestEpochsWiredByDepinject runs a network with x/epochs and an epoch of one
// second: depinject gives the rewards keeper the epochs keeper and registers
// its hooks, and a program from genesis pays at the epoch ends.
func TestEpochsWiredByDepinject(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a network")
	}
	moduleAddr := authtypes.NewModuleAddress(types.ModuleName)
	var bob string
	n := chaintest.Network(t, chaintest.NetworkOptions{
		AppConfig: chaintest.AppConfig(chaintest.AppConfigOptions{
			Prefix: "demo",
			Modules: []chaintest.ExtraModule{
				{Name: epochstypes.ModuleName, Config: &epochsmodulev1.Module{}},
				{Name: types.ModuleName, Config: &types.Module{}},
			},
		}),
		Spec: "testdata/chain.yaml",
		Configure: func(cfg *network.Config) {
			cfg.GenesisState[epochstypes.ModuleName] = cfg.Codec.MustMarshalJSON(epochstypes.NewGenesisState(
				[]epochstypes.EpochInfo{epochstypes.NewGenesisEpochInfo("tick", time.Second)}))

			alice := sdk.MustBech32ifyAddressBytes("demo", []byte("alice_______________"))
			bob = sdk.MustBech32ifyAddressBytes("demo", []byte("bob_________________"))
			start := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
			end := time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)
			denom := cfg.BondDenom
			budget := sdk.NewCoins(sdk.NewInt64Coin(denom, 1000))
			gs := types.DefaultGenesis()
			gs.Programs = []types.Program{{
				Id: 1, Creator: alice, Name: "ticks", Remaining: budget, AmountPerPayout: sdk.NewCoins(sdk.NewInt64Coin(denom, 10)),
				StartTime: start, EndTime: end, NextPayout: end, EpochIdentifier: "tick",
			}}
			gs.Weights = []types.ProgramWeights{{ProgramId: 1, Weights: []types.Weight{{Address: bob, Weight: 1}}}}
			gs.NextProgramId = 2
			cfg.GenesisState[types.ModuleName] = cfg.Codec.MustMarshalJSON(gs)

			var bank banktypes.GenesisState
			cfg.Codec.MustUnmarshalJSON(cfg.GenesisState[banktypes.ModuleName], &bank)
			bank.Balances = append(bank.Balances, banktypes.Balance{
				Address: sdk.MustBech32ifyAddressBytes("demo", moduleAddr), Coins: budget,
			})
			cfg.GenesisState[banktypes.ModuleName] = json.RawMessage(cfg.Codec.MustMarshalJSON(&bank))
		},
	})
	if _, err := n.WaitForHeightWithTimeout(5, time.Minute); err != nil {
		t.Fatal(err)
	}
	q := types.NewQueryClient(n.Validators[0].ClientCtx)
	r, err := q.Program(context.Background(), &types.QueryProgramRequest{Id: 1})
	if err != nil {
		t.Fatal(err)
	}
	if r.Program.Payouts == 0 || r.Program.Remaining.AmountOf(n.Config.BondDenom).GTE(math.NewInt(1000)) {
		t.Fatalf("the epoch program did not pay on the network: %+v", r.Program)
	}
	bal, err := banktypes.NewQueryClient(n.Validators[0].ClientCtx).Balance(context.Background(),
		&banktypes.QueryBalanceRequest{Address: bob, Denom: n.Config.BondDenom})
	if err != nil || !bal.Balance.Amount.IsPositive() {
		t.Fatalf("bob has nothing: %v %v", bal, err)
	}
}
