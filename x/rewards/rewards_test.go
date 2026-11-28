package rewards_test

import (
	"context"
	"os"
	"testing"
	"time"

	"cosmossdk.io/core/appmodule"
	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"

	"github.com/IT-Kamianets/blockchain-testing/chaintest"

	"github.com/IT-Kamianets/blockchain-rewards/x/rewards/keeper"
	rewards "github.com/IT-Kamianets/blockchain-rewards/x/rewards/module"
	"github.com/IT-Kamianets/blockchain-rewards/x/rewards/types"
)

func TestMain(m *testing.M) {
	if err := chaintest.UsePrefix("demo"); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

type env struct {
	*chaintest.App
	k                  keeper.Keeper
	q                  types.QueryClient
	alice, bob, carol  string
	aliceAcc, carolAcc sdk.AccAddress
}

func setup(t testing.TB) *env {
	var k keeper.Keeper
	app := chaintest.NewApp(t, chaintest.Options{
		Spec:           "testdata/chain.yaml",
		StoreKeys:      []string{types.StoreKey},
		ModuleAccounts: map[string][]string{types.ModuleName: nil},
		Codecs:         []module.AppModuleBasic{rewards.AppModule{}},
		Modules: func(a *chaintest.App) map[string]appmodule.AppModule {
			k = keeper.NewKeeper(a.StoreService(types.StoreKey), a.Codec, a.AddressCodec, a.AuthorityBytes(), a.BankKeeper)
			return map[string]appmodule.AppModule{types.ModuleName: rewards.NewAppModule(a.Codec, k, a.AccountKeeper, a.BankKeeper)}
		},
	})
	return &env{
		App: app, k: k, q: types.NewQueryClient(app.QueryConn()),
		alice: app.Address(app.Account("alice")), bob: app.Address(app.Account("bob")), carol: app.Address(app.Account("carol")),
		aliceAcc: app.Account("alice"), carolAcc: app.Account("carol"),
	}
}

func coins(n int64) sdk.Coins { return sdk.NewCoins(sdk.NewInt64Coin("udemo", n)) }

func (e *env) create(t *testing.T, budget, per int64, interval, length time.Duration) uint64 {
	t.Helper()
	start := e.Ctx().BlockTime()
	res := e.MustDeliver(&types.MsgCreateProgram{
		Creator: e.alice, Name: "activity", Budget: coins(budget), AmountPerPayout: coins(per),
		StartTime: start, EndTime: start.Add(length), Interval: interval,
	})
	var out types.MsgCreateProgramResponse
	e.Unpack(res, &out)
	return out.Id
}

func (e *env) program(t *testing.T, id uint64) types.Program {
	t.Helper()
	p, err := e.k.GetProgram(e.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func (e *env) bal(addr string) math.Int {
	bz, _ := e.AddressCodec.StringToBytes(addr)
	return e.Balance(bz, "udemo")
}

func wantErr(t *testing.T, err, target error) {
	t.Helper()
	if !types.IsErr(err, target) {
		t.Fatalf("expected %v, got %v", target, err)
	}
}

func TestPayoutsFollowWeightsAndSchedule(t *testing.T) {
	e := setup(t)
	aliceStart := e.bal(e.alice)
	id := e.create(t, 1000, 100, 10*time.Second, time.Minute)
	if id != 1 {
		t.Fatalf("first program id %d", id)
	}
	if !e.bal(e.alice).Equal(aliceStart.SubRaw(1000)) {
		t.Fatal("the budget must leave the creator")
	}
	e.MustDeliver(&types.MsgReportWeights{Reporter: e.alice, ProgramId: id, Weights: []types.Weight{{Address: e.bob, Weight: 3}, {Address: e.carol, Weight: 1}}})
	bob0, carol0 := e.bal(e.bob), e.bal(e.carol)

	e.NextBlock() // t=5s: the payout due at start runs
	if got := e.bal(e.bob).Sub(bob0); !got.Equal(math.NewInt(75)) {
		t.Fatalf("bob got %s, want 75", got)
	}
	if got := e.bal(e.carol).Sub(carol0); !got.Equal(math.NewInt(25)) {
		t.Fatalf("carol got %s, want 25", got)
	}
	p := e.program(t, id)
	if p.Payouts != 1 || !p.Remaining.Equal(coins(900)) {
		t.Fatalf("after one payout %+v", p)
	}
	e.NextBlock() // t=10s: second payout
	e.NextBlock() // t=15s: nothing due
	if p := e.program(t, id); p.Payouts != 2 || !p.Remaining.Equal(coins(800)) {
		t.Fatalf("after two payouts %+v", p)
	}
}

func TestRoundingDustStaysInTheBudget(t *testing.T) {
	e := setup(t)
	id := e.create(t, 1000, 100, 10*time.Second, time.Minute)
	e.MustDeliver(&types.MsgReportWeights{Reporter: e.alice, ProgramId: id, Weights: []types.Weight{
		{Address: e.bob, Weight: 1}, {Address: e.carol, Weight: 1}, {Address: e.App.Address(e.Account("dave")), Weight: 1},
	}})
	e.NextBlock()
	if p := e.program(t, id); !p.Remaining.Equal(coins(901)) {
		t.Fatalf("33 x 3 paid, 1 must stay: remaining %s", p.Remaining)
	}
}

func TestNoWeightsPausesPayouts(t *testing.T) {
	e := setup(t)
	id := e.create(t, 1000, 100, 5*time.Second, time.Minute)
	e.NextBlock()
	e.NextBlock()
	if p := e.program(t, id); p.Payouts != 0 || !p.Remaining.Equal(coins(1000)) {
		t.Fatalf("paused program paid: %+v", p)
	}
	e.MustDeliver(&types.MsgReportWeights{Reporter: e.alice, ProgramId: id, Weights: []types.Weight{{Address: e.bob, Weight: 1}}})
	e.NextBlock()
	if p := e.program(t, id); p.Payouts != 1 {
		t.Fatalf("resumed program did not pay: %+v", p)
	}
}

func TestProgramEndsAndRefunds(t *testing.T) {
	e := setup(t)
	alice0 := e.bal(e.alice)
	id := e.create(t, 1000, 100, 5*time.Second, 12*time.Second)
	e.MustDeliver(&types.MsgReportWeights{Reporter: e.alice, ProgramId: id, Weights: []types.Weight{{Address: e.bob, Weight: 1}}})
	for i := 0; i < 4; i++ { // 5s, 10s pay; 15s is past the end
		e.NextBlock()
	}
	p := e.program(t, id)
	if !p.Ended || !p.Remaining.IsZero() || p.Payouts != 2 {
		t.Fatalf("program after end %+v", p)
	}
	if got := alice0.Sub(e.bal(e.alice)); !got.Equal(math.NewInt(200)) {
		t.Fatalf("alice should be down exactly the two payouts, is down %s", got)
	}
	if ws, _ := e.k.ProgramWeights(e.Context(), id); len(ws) != 0 {
		t.Fatal("weights of an ended program are removed")
	}
	_, err := e.Deliver(&types.MsgReportWeights{Reporter: e.alice, ProgramId: id, Weights: []types.Weight{{Address: e.bob, Weight: 1}}})
	wantErr(t, err, types.ErrProgramEnded)
}

func TestProgramEndsWhenTheBudgetIsSpent(t *testing.T) {
	e := setup(t)
	id := e.create(t, 250, 100, 5*time.Second, time.Hour)
	e.MustDeliver(&types.MsgReportWeights{Reporter: e.alice, ProgramId: id, Weights: []types.Weight{{Address: e.bob, Weight: 1}}})
	bob0 := e.bal(e.bob)
	for i := 0; i < 4; i++ {
		e.NextBlock()
	}
	p := e.program(t, id)
	if !p.Ended || p.Payouts != 3 || !e.bal(e.bob).Sub(bob0).Equal(math.NewInt(250)) {
		t.Fatalf("100 + 100 + 50, then end: %+v, bob got %s", p, e.bal(e.bob).Sub(bob0))
	}
}

func TestCancelFundAndAuthorization(t *testing.T) {
	e := setup(t)
	id := e.create(t, 1000, 100, 10*time.Second, time.Minute)
	e.MustDeliver(&types.MsgFundProgram{Creator: e.alice, ProgramId: id, Amount: coins(500)})
	if p := e.program(t, id); !p.Remaining.Equal(coins(1500)) {
		t.Fatalf("funded remaining %s", p.Remaining)
	}
	_, err := e.Deliver(&types.MsgFundProgram{Creator: e.bob, ProgramId: id, Amount: coins(1)})
	wantErr(t, err, types.ErrUnauthorized)
	_, err = e.Deliver(&types.MsgReportWeights{Reporter: e.bob, ProgramId: id, Weights: nil})
	wantErr(t, err, types.ErrUnauthorized)
	_, err = e.Deliver(&types.MsgCancelProgram{Creator: e.bob, ProgramId: id})
	wantErr(t, err, types.ErrUnauthorized)
	_, err = e.Deliver(&types.MsgCancelProgram{Creator: e.alice, ProgramId: 99})
	wantErr(t, err, types.ErrProgramNotFound)

	alice0 := e.bal(e.alice)
	res := e.MustDeliver(&types.MsgCancelProgram{Creator: e.alice, ProgramId: id})
	var out types.MsgCancelProgramResponse
	e.Unpack(res, &out)
	if !out.Refunded.Equal(coins(1500)) || !e.bal(e.alice).Sub(alice0).Equal(math.NewInt(1500)) {
		t.Fatalf("refund %s", out.Refunded)
	}
	e.NextBlock() // the cancelled program is out of the queue
	_, err = e.Deliver(&types.MsgCancelProgram{Creator: e.alice, ProgramId: id})
	wantErr(t, err, types.ErrProgramEnded)
}

func TestReporterCanBeAnotherAccount(t *testing.T) {
	e := setup(t)
	start := e.Ctx().BlockTime()
	res := e.MustDeliver(&types.MsgCreateProgram{Creator: e.alice, Reporter: e.carol, Budget: coins(100), AmountPerPayout: coins(10),
		StartTime: start, EndTime: start.Add(time.Minute), Interval: 10 * time.Second})
	var out types.MsgCreateProgramResponse
	e.Unpack(res, &out)
	e.MustDeliver(&types.MsgReportWeights{Reporter: e.carol, ProgramId: out.Id, Weights: []types.Weight{{Address: e.bob, Weight: 1}}})
	_, err := e.Deliver(&types.MsgReportWeights{Reporter: e.alice, ProgramId: out.Id, Weights: nil})
	wantErr(t, err, types.ErrUnauthorized)
	// Another module reports through the keeper.
	if err := e.k.SetWeights(e.Context(), out.Id, []types.Weight{{Address: e.alice, Weight: 2}}); err != nil {
		t.Fatal(err)
	}
}

func TestValidation(t *testing.T) {
	e := setup(t)
	e.NextBlock()
	now := e.Ctx().BlockTime()
	base := types.MsgCreateProgram{Creator: e.alice, Budget: coins(100), AmountPerPayout: coins(10), StartTime: now, EndTime: now.Add(time.Minute), Interval: 10 * time.Second}
	cases := map[string]func(m *types.MsgCreateProgram){
		"start in the past":       func(m *types.MsgCreateProgram) { m.StartTime = now.Add(-time.Second) },
		"end before start":        func(m *types.MsgCreateProgram) { m.EndTime = m.StartTime },
		"interval under a second": func(m *types.MsgCreateProgram) { m.Interval = time.Millisecond },
		"payout denom not budget": func(m *types.MsgCreateProgram) { m.AmountPerPayout = sdk.NewCoins(sdk.NewInt64Coin("ugold", 1)) },
		"empty budget":            func(m *types.MsgCreateProgram) { m.Budget = sdk.NewCoins() },
		"long name":               func(m *types.MsgCreateProgram) { m.Name = string(make([]byte, 200)) },
	}
	for name, mutate := range cases {
		m := base
		mutate(&m)
		if _, err := e.Deliver(&m); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	poor := base
	poor.Creator = e.App.Address(e.Account("nobody"))
	if _, err := e.Deliver(&poor); err == nil {
		t.Error("a budget without funds must fail")
	}

	id := e.create(t, 100, 10, 10*time.Second, time.Minute)
	moduleAddr := e.App.Address(authtypes.NewModuleAddress(types.ModuleName))
	_, err := e.Deliver(&types.MsgReportWeights{Reporter: e.alice, ProgramId: id, Weights: []types.Weight{{Address: moduleAddr, Weight: 1}}})
	wantErr(t, err, types.ErrInvalidWeights)
	_, err = e.Deliver(&types.MsgReportWeights{Reporter: e.alice, ProgramId: id, Weights: []types.Weight{{Address: e.bob, Weight: 0}}})
	wantErr(t, err, types.ErrInvalidWeights)
	_, err = e.Deliver(&types.MsgReportWeights{Reporter: e.alice, ProgramId: id, Weights: []types.Weight{{Address: e.bob, Weight: 1}, {Address: e.bob, Weight: 2}}})
	wantErr(t, err, types.ErrInvalidWeights)

	e.MustDeliver(&types.MsgUpdateParams{Authority: e.Authority, Params: types.Params{MaxRecipients: 1}})
	_, err = e.Deliver(&types.MsgReportWeights{Reporter: e.alice, ProgramId: id, Weights: []types.Weight{{Address: e.bob, Weight: 1}, {Address: e.carol, Weight: 1}}})
	wantErr(t, err, types.ErrInvalidWeights)
	_, err = e.Deliver(&types.MsgUpdateParams{Authority: e.alice, Params: types.DefaultParams()})
	wantErr(t, err, types.ErrInvalidSigner)
}

func TestQueries(t *testing.T) {
	e := setup(t)
	id := e.create(t, 100, 10, 10*time.Second, time.Minute)
	e.create(t, 100, 10, 10*time.Second, time.Minute)
	e.MustDeliver(&types.MsgReportWeights{Reporter: e.alice, ProgramId: id, Weights: []types.Weight{{Address: e.bob, Weight: 2}, {Address: e.carol, Weight: 1}}})
	ctx := context.Background()
	if r, err := e.q.Program(ctx, &types.QueryProgramRequest{Id: id}); err != nil || r.Program.Creator != e.alice {
		t.Fatalf("program %v %v", r, err)
	}
	if r, _ := e.q.Programs(ctx, &types.QueryProgramsRequest{}); len(r.Programs) != 2 {
		t.Fatalf("programs %v", r)
	}
	if r, _ := e.q.Weights(ctx, &types.QueryWeightsRequest{ProgramId: id}); len(r.Weights) != 2 {
		t.Fatalf("weights %v", r)
	}
	if _, err := e.q.Program(ctx, &types.QueryProgramRequest{Id: 42}); err == nil {
		t.Fatal("unknown program must fail")
	}
}

func TestGenesisKeepsTheSchedule(t *testing.T) {
	build := func(t testing.TB) *chaintest.App { return setup(t).App }
	fill := func(app *chaintest.App) {
		start := app.Ctx().BlockTime()
		alice := app.Address(app.Account("alice"))
		app.MustDeliver(&types.MsgCreateProgram{Creator: alice, Budget: coins(1000), AmountPerPayout: coins(100), StartTime: start, EndTime: start.Add(time.Minute), Interval: 10 * time.Second})
		app.MustDeliver(&types.MsgReportWeights{Reporter: alice, ProgramId: 1, Weights: []types.Weight{{Address: app.Address(app.Account("bob")), Weight: 1}}})
	}
	chaintest.GenesisRoundTrip(t, build, fill)

	// The payout queue is rebuilt from genesis: an imported program still pays.
	first := setup(t)
	fill(first.App)
	exported := first.ExportGenesis()
	second := setup(t)
	second.InitGenesis(exported)
	bob0 := second.bal(second.bob)
	second.NextBlock()
	if got := second.bal(second.bob).Sub(bob0); !got.Equal(math.NewInt(100)) {
		t.Fatalf("imported program paid %s", got)
	}
}

func TestModuleRunsOnANetwork(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a network")
	}
	n := chaintest.Network(t, chaintest.NetworkOptions{
		AppConfig: chaintest.AppConfig(chaintest.AppConfigOptions{
			Prefix:  "demo",
			Modules: []chaintest.ExtraModule{{Name: types.ModuleName, Config: &types.Module{}}},
		}),
		Spec: "testdata/chain.yaml",
	})
	if _, err := n.WaitForHeightWithTimeout(3, time.Minute); err != nil {
		t.Fatal(err)
	}
	q := types.NewQueryClient(n.Validators[0].ClientCtx)
	if r, err := q.Params(context.Background(), &types.QueryParamsRequest{}); err != nil || r.Params.MaxRecipients != types.DefaultMaxRecipients {
		t.Fatalf("params over gRPC: %v %v", r, err)
	}
}
