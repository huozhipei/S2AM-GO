package app

import (
	"testing"
)

func TestRankingPolicyValidation(t *testing.T) {
	p := RankingPolicy{CostEnabled: true, TrialEnabled: true}
	p.defaults()
	if err := p.validate(true); err != nil {
		t.Fatal(err)
	}
	if err := p.validate(false); err == nil {
		t.Fatal("accepted cost mode without normalized scoring")
	}
	for _, edit := range []func(*RankingPolicy){func(p *RankingPolicy) { p.TrialIntervalSeconds = 100 }, func(p *RankingPolicy) { p.TrialCostLimit = -1 }, func(p *RankingPolicy) { p.MinRequests = -1 }, func(p *RankingPolicy) { p.PageBudget = 201 }} {
		invalid := p
		edit(&invalid)
		if err := invalid.validate(true); err == nil {
			t.Fatalf("invalid policy accepted: %+v", invalid)
		}
	}
}
