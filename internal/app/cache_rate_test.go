package app

import (
	"math"
	"testing"
	"time"
)

func TestCacheRateFromSamplesUsesCumulativeForSinglePoint(t *testing.T) {
	now := time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)
	samples := []cacheSample{{
		At: now.Add(-time.Minute), Input: 10, Creation: 5, Read: 85,
	}}
	rate, denom, ok := cacheRateFromSamples(samples, now, time.Hour)
	if !ok || denom != 100 || math.Abs(rate-0.85) > 1e-9 {
		t.Fatalf("rate=%v denom=%d ok=%v", rate, denom, ok)
	}
}

func TestCacheRateFromSamplesUsesWindowDelta(t *testing.T) {
	now := time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)
	samples := []cacheSample{
		{At: now.Add(-90 * time.Minute), Input: 100, Creation: 20, Read: 80},
		{At: now.Add(-30 * time.Minute), Input: 110, Creation: 20, Read: 170},
		{At: now, Input: 130, Creation: 25, Read: 245},
	}
	rate, denom, ok := cacheRateFromSamples(samples, now, time.Hour)
	if !ok {
		t.Fatal("expected windowed cache rate")
	}
	// The last sample at or before the 1h cutoff is -90m.
	if denom != 200 || math.Abs(rate-0.825) > 1e-9 {
		t.Fatalf("rate=%v denom=%d", rate, denom)
	}
}

func TestCacheRateFromSamplesHandlesMidnightReset(t *testing.T) {
	now := time.Date(2026, 8, 24, 0, 20, 0, 0, time.UTC)
	samples := []cacheSample{
		{At: now.Add(-40 * time.Minute), Input: 500, Creation: 10, Read: 400},
		{At: now, Input: 8, Creation: 1, Read: 11},
	}
	rate, denom, ok := cacheRateFromSamples(samples, now, time.Hour)
	if !ok || denom != 20 || math.Abs(rate-0.55) > 1e-9 {
		t.Fatalf("rate=%v denom=%d ok=%v", rate, denom, ok)
	}
}

func TestCacheRateFromSamplesZeroTrafficIsUnknown(t *testing.T) {
	now := time.Now().UTC()
	samples := []cacheSample{
		{At: now.Add(-time.Hour), Input: 10, Creation: 0, Read: 10},
		{At: now, Input: 10, Creation: 0, Read: 10},
	}
	if _, _, ok := cacheRateFromSamples(samples, now, time.Hour); ok {
		t.Fatal("zero-delta window must be unknown")
	}
}

func TestAssignWeightedPrioritiesPrefersHigherCacheRate(t *testing.T) {
	accounts := []reconcileAccount{
		{RemoteID: 1, Priority: 9, Rate: float(1), PriorityEnabled: true, CacheRate: float(0.1)},
		{RemoteID: 2, Priority: 9, Rate: float(1), PriorityEnabled: true, CacheRate: float(0.9)},
		{RemoteID: 3, Priority: 4, Rate: float(0.5), PriorityEnabled: false},
	}
	buildReconcilePlanWithOptions(accounts, reconcilePlanOptions{Start: 1, Step: 10, CacheEnabled: true, RateWeight: 0, CacheWeight: 1})
	if accounts[1].Desired != 1 || accounts[0].Desired != 11 {
		t.Fatalf("higher cache rate should rank first: %#v", accounts)
	}
	if accounts[2].Desired != 4 {
		t.Fatalf("disabled account changed: %#v", accounts[2])
	}
}

func TestAssignWeightedPrioritiesKeepsLowRatePreference(t *testing.T) {
	accounts := []reconcileAccount{
		{RemoteID: 1, Priority: 9, Rate: float(2), PriorityEnabled: true, CacheRate: float(1)},
		{RemoteID: 2, Priority: 9, Rate: float(1), PriorityEnabled: true, CacheRate: float(0)},
	}
	buildReconcilePlanWithOptions(accounts, reconcilePlanOptions{Start: 1, Step: 1, CacheEnabled: true, RateWeight: 1, CacheWeight: 0})
	if accounts[1].Desired != 1 || accounts[0].Desired != 2 {
		t.Fatalf("rate-only weighting should match low-rate ranking: %#v", accounts)
	}
}

func TestAssignWeightedPrioritiesCanLetCacheOutrankSlightlyHigherRate(t *testing.T) {
	accounts := []reconcileAccount{
		{RemoteID: 1, Priority: 9, Rate: float(1.0), PriorityEnabled: true, CacheRate: float(0.1)},
		{RemoteID: 2, Priority: 9, Rate: float(1.1), PriorityEnabled: true, CacheRate: float(0.95)},
	}
	buildReconcilePlanWithOptions(accounts, reconcilePlanOptions{Start: 1, Step: 1, CacheEnabled: true, RateWeight: 1, CacheWeight: 1})
	if accounts[1].Desired != 1 || accounts[0].Desired != 2 {
		t.Fatalf("strong cache should outrank a slightly higher rate: %#v", accounts)
	}
}

func timePtr(t time.Time) *time.Time { return &t }

func TestMedianFloat64OddEven(t *testing.T) {
	if medianFloat64([]float64{3, 1, 2}) != 2 {
		t.Fatal("odd median wrong")
	}
	if medianFloat64([]float64{4, 1, 3, 2}) != 2.5 {
		t.Fatal("even median wrong")
	}
	if medianFloat64(nil) != 0 {
		t.Fatal("empty median wrong")
	}
}

func TestAssignNormalizedPrioritiesBasic(t *testing.T) {
	now := time.Now()
	accounts := []reconcileAccount{
		{RemoteID: 1, Rate: float(2.0), PriorityEnabled: true, Platform: "openai", CacheRate: float(0.8), CacheRateTokens: 20000, CacheRateSampledAt: timePtr(now)},
		{RemoteID: 2, Rate: float(1.0), PriorityEnabled: true, Platform: "openai", CacheRate: float(0.5), CacheRateTokens: 20000, CacheRateSampledAt: timePtr(now)},
		{RemoteID: 3, Rate: float(1.0), PriorityEnabled: true, Platform: "openai", CacheRate: float(0.5), CacheRateTokens: 20000, CacheRateSampledAt: timePtr(now)},
	}
	opts := reconcilePlanOptions{
		Start: 1, Step: 10,
		NormEnabled: true, RateWeight: 1.0, CacheWeight: 0.2,
		BandThreshold: 0.05, TokenThreshold: 10000, FreshnessHours: 24,
	}
	buildReconcilePlanWithOptions(accounts, opts)
	if accounts[1].Desired != accounts[2].Desired {
		t.Fatalf("equal accounts should share a band: %d vs %d", accounts[1].Desired, accounts[2].Desired)
	}
	if accounts[0].Desired <= accounts[1].Desired {
		t.Fatalf("higher rate should get worse priority: %d vs %d", accounts[0].Desired, accounts[1].Desired)
	}
}

func TestAssignNormalizedPrioritiesLowConfidenceFallsToBaseline(t *testing.T) {
	stale := time.Now().Add(-48 * time.Hour)
	accounts := []reconcileAccount{
		{RemoteID: 1, Rate: float(1.0), PriorityEnabled: true, Platform: "p", CacheRate: float(0.9), CacheRateTokens: 5, CacheRateSampledAt: &stale},
		{RemoteID: 2, Rate: float(1.0), PriorityEnabled: true, Platform: "p", CacheRate: float(0.1), CacheRateTokens: 5, CacheRateSampledAt: &stale},
	}
	opts := reconcilePlanOptions{
		Start: 1, Step: 1,
		NormEnabled: true, RateWeight: 1.0, CacheWeight: 1.0,
		BandThreshold: 0.001, TokenThreshold: 10000, FreshnessHours: 24,
	}
	buildReconcilePlanWithOptions(accounts, opts)
	if accounts[0].Desired != accounts[1].Desired {
		t.Fatalf("zero confidence accounts should land in same band: %d vs %d", accounts[0].Desired, accounts[1].Desired)
	}
}

func TestAssignWeightedPrioritiesUsesMeanCacheForMissingSamples(t *testing.T) {
	accounts := []reconcileAccount{
		{RemoteID: 1, Priority: 9, Rate: float(1), PriorityEnabled: true, CacheRate: float(1)},
		{RemoteID: 2, Priority: 9, Rate: float(1), PriorityEnabled: true, CacheRate: float(0)},
		{RemoteID: 3, Priority: 9, Rate: float(1), PriorityEnabled: true},
	}
	buildReconcilePlanWithOptions(accounts, reconcilePlanOptions{Start: 1, Step: 1, CacheEnabled: true, RateWeight: 0, CacheWeight: 1})
	if accounts[0].Desired != 1 || accounts[2].Desired != 2 || accounts[1].Desired != 3 {
		t.Fatalf("missing cache rate should use the mean of known samples: %#v", accounts)
	}
}

func TestPriorityBandsAreIndependentOfInputOrder(t *testing.T) {
	permutations := [][]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}}
	for _, normalized := range []bool{true, false} {
		for _, order := range permutations {
			// 相邻分数差在阈值内，首尾差超过阈值，ID 顺序与分数相反。
			delta := 0.04
			if !normalized {
				delta = 0.75e-9
			}
			accounts := make([]reconcileAccount, 0, 3)
			for _, index := range order {
				accounts = append(accounts, reconcileAccount{
					RemoteID: int64(3 - index), Rate: float(1 + float64(index)*delta), PriorityEnabled: true,
				})
			}
			buildReconcilePlanWithOptions(accounts, reconcilePlanOptions{
				Start: 1, Step: 1, NormEnabled: normalized, CacheEnabled: true,
				ReferenceRate: float(1), RateWeight: 1, BandThreshold: 0.05,
			})
			for _, account := range accounts {
				want := 1
				if account.RemoteID == 1 {
					want = 2
				}
				if account.Desired != want {
					t.Fatalf("normalized=%v order=%v id=%d score=%g priority=%d want=%d",
						normalized, order, account.RemoteID, account.Score, account.Desired, want)
				}
			}
		}
	}
}

func TestCacheSnapshotPreservesSampleTimeAcrossRecomputations(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	latest := now.Add(-10 * time.Minute)
	// 输入故意乱序，不能把最后一项或计算时间当作最新采样时间。
	samples := []cacheSample{
		{At: latest, Input: 20, Read: 180},
		{At: now.Add(-40 * time.Minute), Input: 10, Read: 90},
	}
	for _, calculatedAt := range []time.Time{now, now.Add(5 * time.Minute)} {
		snapshot := cacheSnapshotFromSamples(samples, calculatedAt, 30*time.Minute)
		if !snapshot.SampledAt.Equal(latest) || snapshot.Rate == nil || math.Abs(*snapshot.Rate-0.9) > 1e-9 || snapshot.Tokens != 100 {
			t.Fatalf("recomputed snapshot = %+v", snapshot)
		}
	}
}

func TestCacheSnapshotZeroTrafficKeepsActualSampleTime(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	latest := now.Add(-time.Minute)
	snapshot := cacheSnapshotFromSamples([]cacheSample{
		{At: now.Add(-40 * time.Minute), Input: 10, Read: 90},
		{At: latest, Input: 10, Read: 90},
	}, now, 30*time.Minute)
	if snapshot.Rate != nil || snapshot.Tokens != 0 || !snapshot.SampledAt.Equal(latest) {
		t.Fatalf("zero-traffic snapshot = %+v", snapshot)
	}
}
