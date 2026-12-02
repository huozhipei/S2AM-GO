package upstream

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"testing"
	"time"
)

func TestCostUsageUsesAccountAccountingOnly(t *testing.T) {
	ptr := func(v float64) *float64 { return &v }
	for _, tc := range []struct {
		name   string
		u      CostUsage
		cost   float64
		source string
		ok     bool
	}{
		{"account_stats_cost multiplied by account_rate_multiplier", CostUsage{AccountStatsCost: ptr(.2), TotalCost: ptr(10), AccountRateMultiplier: ptr(.04)}, .008, "account_stats_cost", true},
		{"account_stats_cost missing multiplier rejected", CostUsage{AccountStatsCost: ptr(.2), TotalCost: ptr(10)}, 0, "", false},
		{"logged multiplier", CostUsage{TotalCost: ptr(10), AccountRateMultiplier: ptr(.04)}, .4, "logged_rate", true},
		{"missing multiplier", CostUsage{TotalCost: ptr(10)}, 0, "", false},
		{"missing base cost", CostUsage{AccountRateMultiplier: ptr(.04)}, 0, "", false},
		{"negative cost", CostUsage{AccountStatsCost: ptr(-1), AccountRateMultiplier: ptr(.04)}, 0, "", false},
		{"negative multiplier", CostUsage{AccountStatsCost: ptr(.2), AccountRateMultiplier: ptr(-.04)}, 0, "", false},
		{"nonfinite", CostUsage{AccountStatsCost: ptr(math.Inf(1)), AccountRateMultiplier: ptr(.04)}, 0, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cost, source, ok := tc.u.AccountCost()
			if ok != tc.ok || (ok && (math.Abs(cost-tc.cost) > 1e-9 || source != tc.source)) {
				t.Fatalf("cost=%v source=%q ok=%v", cost, source, ok)
			}
		})
	}
}

func TestAccountCostUsageWindowPaginationAndBudget(t *testing.T) {
	end := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	start := end.Add(-time.Hour)
	calls := 0
	client, server := newSub2TestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/api/v1/admin/usage" || r.URL.Query().Get("account_id") != "7" || r.URL.Query().Get("timezone") != "UTC" || r.URL.Query().Get("sort_order") != "desc" {
			t.Errorf("unexpected query %s", r.URL)
		}
		items := make([]map[string]any, 0)
		if r.URL.Query().Get("page") == "1" {
			for i := 0; i < 100; i++ {
				at := end.Add(-time.Minute)
				if i == 0 {
					at = end
				}
				items = append(items, map[string]any{"id": i + 1, "account_id": 7, "created_at": at, "actual_cost": 999, "total_cost": 1, "account_rate_multiplier": .04})
			}
		} else {
			items = append(items, map[string]any{"id": 100, "account_id": 7, "created_at": end.Add(-time.Minute)})
			items = append(items, map[string]any{"id": 101, "account_id": 7, "created_at": start})
			items = append(items, map[string]any{"id": 102, "account_id": 7, "created_at": start.Add(-time.Second)})
		}
		writeSub2Envelope(t, w, map[string]any{"items": items, "total": 103})
	}, "")
	defer server.Close()
	logs, complete, err := client.AccountCostUsage(context.Background(), 7, start, end, 2)
	if err != nil || !complete || len(logs) != 100 || calls != 2 {
		t.Fatalf("len=%d complete=%v calls=%d err=%v", len(logs), complete, calls, err)
	}
	cost, _, ok := logs[0].AccountCost()
	if !ok || cost != .04 {
		t.Fatal("used user-side cost")
	}
	_, complete, err = client.AccountCostUsage(context.Background(), 7, start, end, 1)
	if err != nil || complete {
		t.Fatalf("budget truncation must be partial: %v %v", complete, err)
	}
}

func TestAccountCostUsageRejectsWrongAccount(t *testing.T) {
	client, server := newSub2TestClient(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"code":0,"data":{"items":[{"id":1,"account_id":8,"created_at":"2026-12-02T12:00:00Z"}],"total":1}}`)
	}, "")
	defer server.Close()
	_, _, err := client.AccountCostUsage(context.Background(), 7, time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC), 1)
	if err == nil {
		t.Fatal("accepted cross-account data")
	}
}
