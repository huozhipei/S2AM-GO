package app

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/langrenjh-alt/S2AM-GO/internal/upstream"
)

const (
	errorSamplePageSize    = 100
	errorSampleConcurrency = 4
	errorSampleTimeout     = 20 * time.Second
)

// errorPhaseIsAccountable returns true for phases we attribute to the account.
func errorPhaseIsAccountable(phase string) bool {
	switch phase {
	case "upstream", "account_auth":
		return true
	}
	return false
}

// sampleSiteErrorRates fetches per-account ops/requests (error + success kinds)
// within the site window and writes error_rate / error_rate_requests /
// error_rate_sampled_at for each priority-enabled account.
// The returned coverage is "ok", "partial", or "unavailable".
func (a *App) sampleSiteErrorRates(ctx context.Context, siteID, ownerFilter string) (string, error) {
	site, err := a.siteSecret(ctx, siteID, ownerFilter)
	if err != nil {
		return "unavailable", err
	}
	var windowSeconds, pageBudget, requestThreshold int
	if err := a.db.QueryRow(ctx, `SELECT error_window_seconds,error_page_budget,error_request_threshold FROM sites WHERE id=$1`, siteID).
		Scan(&windowSeconds, &pageBudget, &requestThreshold); err != nil {
		return "unavailable", err
	}

	client, err := a.sub2Client(site)
	if err != nil {
		return "unavailable", err
	}

	now := time.Now().UTC()
	startTime := now.Add(-time.Duration(windowSeconds) * time.Second)

	rows, err := a.db.Query(ctx, `
		SELECT a.id,a.remote_id FROM upstream_accounts a
		WHERE a.site_id=$1 AND a.deleted_at IS NULL AND a.priority_enabled`, siteID)
	if err != nil {
		return "unavailable", err
	}
	type accountTarget struct {
		ID       string
		RemoteID int64
	}
	targets := make([]accountTarget, 0)
	for rows.Next() {
		var t accountTarget
		if err := rows.Scan(&t.ID, &t.RemoteID); err != nil {
			rows.Close()
			return "unavailable", err
		}
		targets = append(targets, t)
	}
	rows.Close()
	if len(targets) == 0 {
		_, _ = a.db.Exec(ctx, `UPDATE sites SET error_coverage='ok',error_last_sync_at=$2,updated_at=now() WHERE id=$1`, siteID, now)
		return "ok", nil
	}

	// Probe availability with the first account's error page.
	probeCtx, cancel := context.WithTimeout(ctx, errorSampleTimeout)
	_, probeErr := client.ListAccountOpsRequests(probeCtx, targets[0].RemoteID, "error", startTime, now, 1, 1)
	cancel()
	if probeErr != nil && isHTTPUnavailable(probeErr) {
		_, _ = a.db.Exec(ctx, `UPDATE sites SET error_coverage='unavailable',error_last_sync_at=$2,updated_at=now() WHERE id=$1`, siteID, now)
		return "unavailable", nil
	}

	type accountRate struct {
		ID       string
		Rate     *float64
		Requests int
		Partial  bool
		Skipped  bool
	}
	rateResults := make([]accountRate, len(targets))
	sem := make(chan struct{}, errorSampleConcurrency)
	var mu sync.Mutex
	var wg sync.WaitGroup

	for idx, target := range targets {
		idx, target := idx, target
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()

			errMap := make(map[string]struct{})
			sucMap := make(map[string]struct{})
			acctPartial := false
			skipped := false

		fetchKind:
			for _, kind := range []string{"error", "success"} {
				for page := 1; page <= pageBudget; page++ {
					reqCtx, cancel := context.WithTimeout(ctx, errorSampleTimeout)
					r, fetchErr := client.ListAccountOpsRequests(reqCtx, target.RemoteID, kind, startTime, now, page, errorSamplePageSize)
					cancel()
					if fetchErr != nil {
						if isHTTPUnavailable(fetchErr) {
							skipped = true
							break fetchKind
						}
						a.logger.Warn("error rate sample failed",
							slog.String("site_id", siteID),
							slog.Int64("remote_id", target.RemoteID),
							slog.String("kind", kind),
							slog.Any("error", fetchErr))
						skipped = true
						break fetchKind
					}
					for _, item := range r.Items {
						if item.RequestID == "" {
							continue
						}
						if kind == "error" {
							if errorPhaseIsAccountable(item.Phase) {
								errMap[item.RequestID] = struct{}{}
							}
						} else {
							sucMap[item.RequestID] = struct{}{}
						}
					}
					if len(r.Items) < errorSamplePageSize {
						break
					}
					if page == pageBudget && r.Total > pageBudget*errorSamplePageSize {
						acctPartial = true
						break
					}
				}
			}

			// A request that errored on this account then succeeded after retry
			// is still attributed to this account (kept in errMap).
			denominator := len(errMap) + len(sucMap)
			total := denominator
			var rate *float64
			if denominator > 0 {
				v := float64(len(errMap)) / float64(denominator)
				rate = &v
			}
			mu.Lock()
			rateResults[idx] = accountRate{
				ID: target.ID, Rate: rate,
				Requests: total, Partial: acctPartial, Skipped: skipped,
			}
			mu.Unlock()
		}()
	}
	wg.Wait()

	coverage := "ok"
	for _, r := range rateResults {
		if r.ID == "" || r.Skipped {
			continue
		}
		if r.Partial {
			coverage = "partial"
		}
		if r.Requests < requestThreshold {
			// Not enough samples: clear stored rate so confidence is 0.
			_, _ = a.db.Exec(ctx, `UPDATE upstream_accounts SET error_rate=NULL,error_rate_requests=$2,error_rate_sampled_at=$3,updated_at=now() WHERE id=$1`,
				r.ID, r.Requests, now)
		} else {
			_, _ = a.db.Exec(ctx, `UPDATE upstream_accounts SET error_rate=$2,error_rate_requests=$3,error_rate_sampled_at=$4,updated_at=now() WHERE id=$1`,
				r.ID, r.Rate, r.Requests, now)
		}
	}

	_, _ = a.db.Exec(ctx, `UPDATE sites SET error_coverage=$2,error_last_sync_at=$3,updated_at=now() WHERE id=$1`, siteID, coverage, now)
	return coverage, nil
}

func isHTTPUnavailable(err error) bool {
	if err == nil {
		return false
	}
	var httpErr *upstream.HTTPError
	if !errors.As(err, &httpErr) {
		return false
	}
	switch httpErr.Status {
	case http.StatusNotFound, http.StatusMethodNotAllowed,
		http.StatusGone, http.StatusNotImplemented,
		http.StatusServiceUnavailable, http.StatusForbidden:
		return true
	}
	return false
}
