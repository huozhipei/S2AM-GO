package app

import (
	"testing"
	"time"
)

func float(value float64) *float64 { return &value }
func integer(value int) *int       { return &value }

func TestBuildReconcilePlanDenseGlobalOrdering(t *testing.T) {
	accounts := []reconcileAccount{
		{RemoteID: 3, Priority: 90, Rate: float(1), PriorityEnabled: true},
		{RemoteID: 1, Priority: 90, Rate: float(0.5), PriorityEnabled: true},
		{RemoteID: 2, Priority: 90, Rate: float(0.5), PriorityEnabled: true},
		{RemoteID: 4, Priority: 7, Rate: float(0.1), PriorityEnabled: false},
	}
	buildReconcilePlan(accounts, 1, 10)
	if accounts[0].Desired != 11 || accounts[1].Desired != 1 || accounts[2].Desired != 1 {
		t.Fatalf("unexpected dense priorities: %#v", accounts)
	}
	if accounts[3].Desired != 7 {
		t.Fatalf("disabled account priority changed: %#v", accounts[3])
	}
}

func TestBuildReconcilePlanGroupGuardOperators(t *testing.T) {
	groupRate := float(1)
	accounts := []reconcileAccount{
		{Priority: 1, Rate: float(1), GuardEnabled: true, GuardOperator: "gte", GuardPriority: 999, Groups: []GroupSummary{{RateMultiplier: groupRate}}},
		{Priority: 2, Rate: float(1), GuardEnabled: true, GuardOperator: "gt", GuardPriority: 998, Groups: []GroupSummary{{RateMultiplier: groupRate}}},
		{Priority: 999, Rate: float(0.5), GuardHolding: true, RestorePriority: integer(4)},
	}
	buildReconcilePlan(accounts, 1, 1)
	if !accounts[0].Violation || accounts[0].Desired != 999 {
		t.Fatalf("GTE guard was not applied: %#v", accounts[0])
	}
	if accounts[1].Violation || accounts[1].Desired != 2 {
		t.Fatalf("GT guard incorrectly matched equality: %#v", accounts[1])
	}
	if accounts[2].Desired != 4 || accounts[2].Violation {
		t.Fatalf("fixed priority was not restored: %#v", accounts[2])
	}
}

func TestBuildReconcilePlanGuardOverridesSorting(t *testing.T) {
	accounts := []reconcileAccount{{
		Priority: 50, Rate: float(2), PriorityEnabled: true, GuardEnabled: true,
		GuardOperator: "gt", GuardPriority: 999, Groups: []GroupSummary{{RateMultiplier: float(1)}},
	}}
	buildReconcilePlan(accounts, 1, 1)
	if accounts[0].Desired != 999 || !accounts[0].Violation {
		t.Fatalf("guard must override sorted priority: %#v", accounts[0])
	}
}

func TestDirectionalDebounceConvergesUnderBandJitterAndProtectsUnscored(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

	// Promotion with fluctuating target bands (2 -> 1 -> 2) from CurrentBand=5 must converge to conservative band 2.
	promo := []reconcileAccount{{
		ID: "p1", Priority: 51, Desired: 51, PriorityEnabled: true, Scored: true,
		CurrentBand: 5, LastChangedAt: timePtr(now.Add(-20 * time.Minute)),
	}}
	for idx, suggested := range []int{2, 1, 2} {
		promo[0].SuggestBand = suggested
		promo[0].SuggestReason = "test"
		applyNormalizedDebounce(promo, 1, 10, 3, 600, now.Add(time.Duration(idx)*time.Minute))
		if idx < 2 && promo[0].CurrentBand != 5 {
			t.Fatalf("round %d promoted early: %+v", idx, promo[0])
		}
	}
	if promo[0].CurrentBand != 2 || promo[0].Desired != 21 || promo[0].PendingBand != nil || promo[0].PendingCount != 0 {
		t.Fatalf("expected conservative promotion to band 2 (priority 21), got %+v", promo[0])
	}

	// Demotion with fluctuating target bands (2 -> 3 -> 2) from CurrentBand=0 must converge to conservative band 2.
	demo := []reconcileAccount{{
		ID: "d1", Priority: 1, Desired: 1, PriorityEnabled: true, Scored: true,
		CurrentBand: 0, LastChangedAt: timePtr(now.Add(-20 * time.Minute)),
	}}
	for idx, suggested := range []int{2, 3, 2} {
		demo[0].SuggestBand = suggested
		demo[0].SuggestReason = "test"
		applyNormalizedDebounce(demo, 1, 10, 3, 600, now.Add(time.Duration(idx)*time.Minute))
	}
	if demo[0].CurrentBand != 2 || demo[0].Desired != 21 {
		t.Fatalf("expected conservative demotion to band 2 (priority 21), got %+v", demo[0])
	}

	// Direction reversal (0 -> 3 from CurrentBand=1) must reset PendingCount to 1.
	rev := []reconcileAccount{{
		ID: "r1", Priority: 11, Desired: 11, PriorityEnabled: true, Scored: true,
		CurrentBand: 1, LastChangedAt: timePtr(now.Add(-20 * time.Minute)),
	}}
	rev[0].SuggestBand = 0
	applyNormalizedDebounce(rev, 1, 10, 2, 0, now)
	rev[0].SuggestBand = 3
	applyNormalizedDebounce(rev, 1, 10, 2, 0, now.Add(time.Minute))
	if rev[0].CurrentBand != 1 || rev[0].PendingCount != 1 || rev[0].PendingBand == nil || *rev[0].PendingBand != 3 {
		t.Fatalf("direction reversal did not reset streak: %+v", rev[0])
	}

	// Unscored account (Rate == nil) must keep manual priority rather than snapping to band 0.
	unscored := []reconcileAccount{{
		ID: "u1", Priority: 37, Desired: 37, PriorityEnabled: true, Scored: false, CurrentBand: -1,
	}}
	applyNormalizedDebounce(unscored, 1, 10, 1, 0, now)
	if unscored[0].Desired != 37 || unscored[0].CurrentBand != -1 {
		t.Fatalf("unscored account priority changed: %+v", unscored[0])
	}
}
