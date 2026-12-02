package upstream

import (
	"context"
	"errors"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// CostUsage contains only ranking inputs; never retain request bodies or user identifiers.
type CostUsage struct {
	ID                    int64     `json:"id"`
	AccountID             int64     `json:"account_id"`
	Model                 string    `json:"model"`
	UpstreamModel         *string   `json:"upstream_model"`
	ServiceTier           *string   `json:"service_tier"`
	BillingMode           *string   `json:"billing_mode"`
	InputTokens           int64     `json:"input_tokens"`
	OutputTokens          int64     `json:"output_tokens"`
	CacheCreationTokens   int64     `json:"cache_creation_tokens"`
	CacheReadTokens       int64     `json:"cache_read_tokens"`
	TotalCost             *float64  `json:"total_cost"`
	AccountRateMultiplier *float64  `json:"account_rate_multiplier"`
	AccountStatsCost      *float64  `json:"account_stats_cost"`
	CreatedAt             time.Time `json:"created_at"`
}

// AccountCost is the upstream's account-side accounting estimate, never user actual_cost.
func (u CostUsage) AccountCost() (float64, string, bool) {
	if u.AccountStatsCost != nil {
		v := *u.AccountStatsCost
		return v, "account_stats_cost", !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0
	}
	// Missing multiplier is historical/unknown data. Do not guess today's multiplier.
	if u.TotalCost == nil || u.AccountRateMultiplier == nil {
		return 0, "", false
	}
	r, c := *u.AccountRateMultiplier, *u.TotalCost
	v := r * c
	return v, "logged_rate", !math.IsNaN(v) && !math.IsInf(v, 0) && r >= 0 && c >= 0
}

// AccountCostUsage retrieves a bounded, descending snapshot. Date filters are day-only
// in Sub2API; enforce the precise half-open sampling window locally.
func (c *Sub2Client) AccountCostUsage(ctx context.Context, accountID int64, start, end time.Time, pageBudget int) ([]CostUsage, bool, error) {
	if accountID <= 0 || !end.After(start) || pageBudget < 1 || pageBudget > 200 {
		return nil, false, errors.New("invalid cost usage window")
	}
	const pageSize = 100
	result := make([]CostUsage, 0)
	seen := map[int64]bool{}
	for page := 1; page <= pageBudget; page++ {
		q := url.Values{"account_id": {strconv.FormatInt(accountID, 10)}, "start_date": {start.UTC().Format("2006-01-02")}, "end_date": {end.UTC().Format("2006-01-02")}, "timezone": {"UTC"}, "sort_by": {"created_at"}, "sort_order": {"desc"}, "page": {strconv.Itoa(page)}, "page_size": {"100"}, "exact_total": {"true"}}
		raw, err := c.request(ctx, http.MethodGet, "/usage?"+q.Encode(), nil, "application/json")
		if err != nil {
			return nil, false, err
		}
		items, total, err := decodeList[CostUsage](raw)
		if err != nil {
			return nil, false, err
		}
		beforeWindow := false
		for _, item := range items {
			if item.ID <= 0 || item.AccountID != accountID || item.CreatedAt.IsZero() {
				return nil, false, errors.New("invalid account cost usage record")
			}
			if item.CreatedAt.Before(start) {
				beforeWindow = true
				continue
			}
			if !item.CreatedAt.Before(end) || seen[item.ID] {
				continue
			}
			seen[item.ID] = true
			result = append(result, item)
		}
		if beforeWindow || len(items) < pageSize || (total >= 0 && total != listTotalDirect && page*pageSize >= total) {
			return result, true, nil
		}
	}
	return result, false, nil
}
