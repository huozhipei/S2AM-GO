package app

import (
	"github.com/langrenjh-alt/S2AM-GO/internal/upstream"
	"testing"
	"time"
)

func TestCostRankingUsesCommonBasketAndRelativeBands(t *testing.T) {
	now := time.Now().UTC()
	p := RankingPolicy{CostEnabled: true}
	p.defaults()
	// First account has expensive-model-heavy traffic. Compare the SAME model mix.
	makeAccount := func(id int64, factor float64, cheapN, expensiveN int) reconcileAccount {
		strata := map[string]CostStratum{"cheap": {Requests: cheapN, Tokens: int64(cheapN) * 10000, Cost: float64(cheapN) * .01 * factor}, "expensive": {Requests: expensiveN, Tokens: int64(expensiveN) * 10000, Cost: float64(expensiveN) * .1 * factor}}
		return reconcileAccount{RemoteID: id, Priority: 9, Rate: float(.04), PriorityEnabled: true, Platform: "openai", CostSnapshot: CostSnapshot{Coverage: "ok", SampledAt: &now, Requests: cheapN + expensiveN, InputTokens: 1000000, Tokens: int64(cheapN+expensiveN) * 10000, Strata: strata}}
	}
	for _, order := range [][]int{{0, 1, 2}, {2, 1, 0}, {1, 2, 0}} {
		base := []reconcileAccount{makeAccount(3, 1, 10, 90), makeAccount(2, 1.01, 90, 10), makeAccount(1, 1.1, 50, 50)}
		accounts := []reconcileAccount{base[order[0]], base[order[1]], base[order[2]]}
		buildReconcilePlanWithOptions(accounts, reconcilePlanOptions{Start: 1, Step: 1, NormEnabled: true, Policy: p})
		for _, acc := range accounts {
			want := 1
			if acc.RemoteID == 1 {
				want = 2
			}
			if acc.CostBlocked || acc.Desired != want {
				t.Fatalf("id=%d desired=%d blocked=%v reason=%s", acc.RemoteID, acc.Desired, acc.CostBlocked, acc.SuggestReason)
			}
		}
	}
}

func TestCostRankingHoldsUnknownStaleAndIncomparableAccounts(t *testing.T) {
	now := time.Now().UTC()
	p := RankingPolicy{CostEnabled: true}
	p.defaults()
	for _, mode := range []string{"stale", "no overlap", "low coverage", "zero cost", "low requests"} {
		t.Run(mode, func(t *testing.T) {
			accounts := []reconcileAccount{}
			for i := 0; i < 2; i++ {
				accounts = append(accounts, reconcileAccount{RemoteID: int64(i + 1), Priority: 7 + i, Rate: float(.04), PriorityEnabled: true, Platform: "openai", CostSnapshot: CostSnapshot{Coverage: "ok", SampledAt: &now, Requests: 100, InputTokens: 1000000, Tokens: 1000000, Strata: map[string]CostStratum{"model": {Requests: 100, Tokens: 1000000, Cost: 1}}}})
			}
			switch mode {
			case "stale":
				old := now.Add(-10 * time.Minute)
				accounts[1].CostSnapshot.SampledAt = &old
			case "no overlap":
				accounts[1].CostSnapshot.Strata = map[string]CostStratum{"different": {Requests: 100, Tokens: 1000000, Cost: 1}}
			case "low coverage":
				accounts[1].CostSnapshot.Tokens = 10000000
			case "zero cost":
				accounts[1].CostSnapshot.Strata["model"] = CostStratum{Requests: 100, Tokens: 1000000, Cost: 0}
			case "low requests":
				accounts[1].CostSnapshot.Requests = 1
			}
			buildReconcilePlanWithOptions(accounts, reconcilePlanOptions{Start: 1, Step: 1, NormEnabled: true, Policy: p})
			for _, acc := range accounts {
				if !acc.CostBlocked || acc.Desired != acc.Priority {
					t.Fatalf("unknown cost changed priority: %+v", acc)
				}
			}
		})
	}
}

func TestCostStratumSeparatesWorkloads(t *testing.T) {
	base := upstream.CostUsage{Model: "model-a", InputTokens: 10000, OutputTokens: 100}
	key, _, _, ok := costStratum(base)
	if !ok {
		t.Fatal("valid record rejected")
	}
	for _, change := range []func(*upstream.CostUsage){func(u *upstream.CostUsage) { u.Model = "model-b" }, func(u *upstream.CostUsage) { u.InputTokens = 100000 }, func(u *upstream.CostUsage) { u.OutputTokens = 10000 }, func(u *upstream.CostUsage) { v := "priority"; u.ServiceTier = &v }} {
		other := base
		change(&other)
		got, _, _, ok := costStratum(other)
		if !ok || got == key {
			t.Fatal("different workload merged")
		}
	}
}

func TestCostRankingPrunesOutliersWithoutFreezingComparablePeers(t *testing.T) {
	now := time.Now().UTC()
	p := RankingPolicy{CostEnabled: true}
	p.defaults()

	for _, outlierKind := range []string{"disjoint_model", "low_coverage", "zero_cost"} {
		t.Run(outlierKind, func(t *testing.T) {
			for _, perm := range [][]int{{0, 1, 2}, {2, 0, 1}, {1, 2, 0}} {
				cheap := reconcileAccount{
					RemoteID: 10, Priority: 8, Rate: float(.04), PriorityEnabled: true, Platform: "openai",
					CostSnapshot: CostSnapshot{Coverage: "ok", SampledAt: &now, Requests: 50, InputTokens: 500000, Tokens: 500000, Cost: 0.5, Strata: map[string]CostStratum{"main": {Requests: 50, Tokens: 500000, Cost: 0.5}}},
				}
				expensive := reconcileAccount{
					RemoteID: 20, Priority: 8, Rate: float(.08), PriorityEnabled: true, Platform: " OpenAI ",
					CostSnapshot: CostSnapshot{Coverage: "ok", SampledAt: &now, Requests: 50, InputTokens: 500000, Tokens: 500000, Cost: 1.0, Strata: map[string]CostStratum{"main": {Requests: 50, Tokens: 500000, Cost: 1.0}}},
				}
				outlier := reconcileAccount{
					RemoteID: 30, Priority: 9, Rate: float(.05), PriorityEnabled: true, Platform: "OPENAI",
					CostSnapshot: CostSnapshot{Coverage: "ok", SampledAt: &now, Requests: 50, InputTokens: 500000, Tokens: 500000, Cost: 0.6, Strata: map[string]CostStratum{"other": {Requests: 50, Tokens: 500000, Cost: 0.6}}},
				}
				switch outlierKind {
				case "low_coverage":
					outlier.CostSnapshot = CostSnapshot{
						Coverage: "ok", SampledAt: &now, Requests: 50, InputTokens: 1000000, Tokens: 1000000, Cost: 1.0,
						Strata: map[string]CostStratum{
							"main":  {Requests: 10, Tokens: 200000, Cost: 0.2},
							"other": {Requests: 40, Tokens: 800000, Cost: 0.8},
						},
					}
				case "zero_cost":
					outlier.CostSnapshot = CostSnapshot{
						Coverage: "ok", SampledAt: &now, Requests: 50, InputTokens: 500000, Tokens: 500000, Cost: 0,
						Strata: map[string]CostStratum{"main": {Requests: 50, Tokens: 500000, Cost: 0}},
					}
				}
				base := []reconcileAccount{cheap, expensive, outlier}
				accounts := []reconcileAccount{base[perm[0]], base[perm[1]], base[perm[2]]}
				buildReconcilePlanWithOptions(accounts, reconcilePlanOptions{Start: 1, Step: 1, NormEnabled: true, Policy: p})
				for _, acc := range accounts {
					switch acc.RemoteID {
					case 10:
						if acc.CostBlocked || acc.Desired != 1 {
							t.Fatalf("perm=%v cheap peer blocked: %+v", perm, acc)
						}
					case 20:
						if acc.CostBlocked || acc.Desired != 2 {
							t.Fatalf("perm=%v expensive peer blocked: %+v", perm, acc)
						}
					case 30:
						if !acc.CostBlocked || acc.Desired != 9 {
							t.Fatalf("perm=%v outlier was not held at priority 9: %+v", perm, acc)
						}
					}
				}
			}
		})
	}
}
