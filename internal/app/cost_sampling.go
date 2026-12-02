package app

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/langrenjh-alt/S2AM-GO/internal/upstream"
)

func costStratum(u upstream.CostUsage) (string, int64, int64, bool) {
	if u.InputTokens < 0 || u.OutputTokens < 0 || u.CacheCreationTokens < 0 || u.CacheReadTokens < 0 {
		return "", 0, 0, false
	}
	// Guard sums against overflow and malformed giant payloads.
	for _, n := range []int64{u.InputTokens, u.OutputTokens, u.CacheCreationTokens, u.CacheReadTokens} {
		if n > 1e12 {
			return "", 0, 0, false
		}
	}
	input := u.InputTokens + u.CacheCreationTokens + u.CacheReadTokens
	tokens := input + u.OutputTokens
	if tokens <= 0 || u.Model == "" || (u.BillingMode != nil && *u.BillingMode != "" && *u.BillingMode != "token") {
		return "", 0, 0, false
	}
	model := u.Model
	if u.UpstreamModel != nil && *u.UpstreamModel != "" {
		model = *u.UpstreamModel
	}
	tier := "default"
	if u.ServiceTier != nil && *u.ServiceTier != "" {
		tier = *u.ServiceTier
	}
	size := 0
	for _, limit := range []int64{4096, 16384, 65536, 200000} {
		if input > limit {
			size++
		}
	}
	outputBucket := int(math.Min(float64(u.OutputTokens)/float64(tokens)*5, 4))
	key, _ := json.Marshal([]any{model, tier, size, outputBucket})
	return string(key), input, tokens, true
}

func (a *App) sampleRankingMetrics(ctx context.Context, siteID, ownerID string) (resultErr error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	unlock, lockErr := a.lockSiteRanking(ctx, "cost-sample:"+siteID)
	if lockErr != nil {
		return lockErr
	}
	defer unlock()
	// Release leases even when the request timed out; report failed freshness explicitly.
	defer func() {
		finishCtx, finishCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer finishCancel()
		var message any
		if resultErr != nil {
			message = truncateError(resultErr)
		}
		_, err := a.db.Exec(finishCtx, `UPDATE sites SET ranking_sample_lease_until=NULL,next_ranking_sample_at=now()+interval '60 seconds',ranking_sample_at=CASE WHEN $2::text IS NULL THEN now() ELSE ranking_sample_at END,ranking_sample_error=$2 WHERE id=$1`, siteID, message)
		if resultErr == nil {
			resultErr = err
		}
	}()
	site, err := a.siteSecret(ctx, siteID, ownerID)
	if err != nil {
		return err
	}
	var policy RankingPolicy
	if err = a.db.QueryRow(ctx, `SELECT ranking_policy FROM sites WHERE id=$1`, siteID).Scan(&policy); err != nil {
		return err
	}
	policy.defaults()
	if !policy.CostEnabled && !policy.TrialEnabled {
		return nil
	}
	client, err := a.sub2Client(site)
	if err != nil {
		return err
	}
	rows, err := a.db.Query(ctx, `SELECT id::text,remote_id FROM upstream_accounts WHERE site_id=$1 AND deleted_at IS NULL AND priority_enabled ORDER BY remote_id`, siteID)
	if err != nil {
		return err
	}
	type target struct {
		id     string
		remote int64
	}
	var targets []target
	for rows.Next() {
		var t target
		if err = rows.Scan(&t.id, &t.remote); err != nil {
			rows.Close()
			return err
		}
		targets = append(targets, t)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	now := time.Now().UTC()
	start := now.Add(-time.Duration(policy.WindowSeconds) * time.Second)
	failed := 0
	for _, t := range targets {
		logs, complete, fetchErr := client.AccountCostUsage(ctx, t.remote, start, now, policy.PageBudget)
		snapshot := CostSnapshot{Coverage: "ok", SampledAt: &now, Strata: map[string]CostStratum{}}
		if fetchErr != nil {
			snapshot.Coverage = "unavailable"
			snapshot.Message = "成本用量读取失败"
			snapshot.SampledAt = nil
		} else if !complete {
			snapshot.Coverage = "partial"
			snapshot.Message = "分页预算不足，未覆盖完整统计窗口"
		}
		tx, err := a.db.Begin(ctx)
		if err != nil {
			return err
		}
		for _, u := range logs {
			key, input, tokens, valid := costStratum(u)
			cost, source, hasCost := u.AccountCost()
			if !valid || !hasCost {
				snapshot.Coverage = "partial"
				snapshot.Message = "部分日志缺少可比较的账号成本或 Token 数据"
				continue
			}
			snapshot.Requests++
			snapshot.InputTokens += input
			snapshot.Tokens += tokens
			snapshot.Cost += cost
			st := snapshot.Strata[key]
			st.Requests++
			st.Tokens += tokens
			st.Cost += cost
			snapshot.Strata[key] = st
			_, err = tx.Exec(ctx, `INSERT INTO account_cost_samples(account_id,usage_id,sampled_at,stratum,tokens,input_tokens,cost,cost_source) VALUES($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT(account_id,usage_id) DO NOTHING`, t.id, u.ID, u.CreatedAt, key, tokens, input, cost, source)
			if err != nil {
				break
			}
		}
		if snapshot.Coverage != "ok" {
			failed++
		}
		if err == nil {
			_, err = tx.Exec(ctx, `UPDATE upstream_accounts SET cost_snapshot=$2 WHERE id=$1`, t.id, snapshot)
		}
		if err == nil {
			err = tx.Commit(ctx)
		} else {
			_ = tx.Rollback(ctx)
		}
		if err != nil {
			return err
		}
	}
	_, err = a.db.Exec(ctx, `DELETE FROM account_cost_samples c USING upstream_accounts a WHERE c.account_id=a.id AND a.site_id=$1 AND c.sampled_at<now()-interval '48 hours'`, siteID)
	if err != nil {
		return err
	}
	if failed > 0 {
		return fmt.Errorf("%d 个账号的成本采样不完整", failed)
	}
	return nil
}

func costSnapshotReady(s CostSnapshot, p RankingPolicy, now time.Time) bool {
	return s.Coverage == "ok" && s.SampledAt != nil && !s.SampledAt.After(now.Add(time.Minute)) && now.Sub(*s.SampledAt) <= 5*time.Minute && s.Requests >= p.MinRequests && s.InputTokens >= p.MinTokens && len(s.Strata) > 0
}

// Compare a shared workload basket, never each account's unadjusted cost/request.
// Outlier accounts without comparable shared strata stay held individually without freezing comparable peers.
func assignCostPriorities(accounts []*reconcileAccount, start, step int, p RankingPolicy) {
	groups := map[string][]*reconcileAccount{}
	platformKeys := make([]string, 0)
	now := time.Now().UTC()
	for _, acc := range accounts {
		acc.CostBlocked = true
		acc.SuggestReason = "成本样本不足或过期，保留当前优先级"
		if costSnapshotReady(acc.CostSnapshot, p, now) {
			key := normalizePlatformKey(acc.Platform)
			if _, exists := groups[key]; !exists {
				platformKeys = append(platformKeys, key)
			}
			groups[key] = append(groups[key], acc)
		}
	}
	sort.Strings(platformKeys)
	for _, key := range platformKeys {
		assignCostGroup(groups[key], start, step, p)
	}
}

func costReason(unit float64, coverage float64) string {
	return fmt.Sprintf("账号账面成本，共同比较篮子 $%.6f/百万Token，覆盖 %.0f%%", unit, coverage*100)
}

func isValidCostStratum(st CostStratum) bool {
	return st.Requests >= 3 && st.Tokens > 0 && isFinite(st.Cost) && st.Cost > 0
}

func commonComparableStrata(peers []*reconcileAccount) ([]string, map[*reconcileAccount]int64, bool) {
	if len(peers) < 2 {
		return nil, nil, false
	}
	var keys []string
	for key, st := range peers[0].CostSnapshot.Strata {
		if !isValidCostStratum(st) {
			continue
		}
		common := true
		for _, acc := range peers[1:] {
			peer, ok := acc.CostSnapshot.Strata[key]
			if !ok || !isValidCostStratum(peer) {
				common = false
				break
			}
		}
		if common {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	covered := make(map[*reconcileAccount]int64, len(peers))
	if len(keys) == 0 {
		return nil, covered, false
	}
	allCovered := true
	for _, acc := range peers {
		var sum int64
		for _, key := range keys {
			sum += acc.CostSnapshot.Strata[key].Tokens
		}
		covered[acc] = sum
		if float64(sum) < .5*float64(acc.CostSnapshot.Tokens) {
			allCovered = false
		}
	}
	return keys, covered, allCovered
}

func assignCostGroup(group []*reconcileAccount, start, step int, p RankingPolicy) {
	if len(group) < 2 {
		if len(group) == 1 {
			group[0].SuggestReason = "缺少可共同比较的同平台账号，保留当前优先级"
		}
		return
	}
	// Deterministic initial ordering ensures outlier pruning never depends on input order.
	ordered := append([]*reconcileAccount(nil), group...)
	sort.Slice(ordered, func(i, j int) bool {
		return ordered[i].RemoteID < ordered[j].RemoteID
	})

	filtered := make([]*reconcileAccount, 0, len(ordered))
	hadZeroCost := false
	for _, acc := range ordered {
		hasZeroCostStratum := !isFinite(acc.CostSnapshot.Cost) || acc.CostSnapshot.Cost < 0
		var validTokens int64
		for _, st := range acc.CostSnapshot.Strata {
			if st.Requests >= 3 && st.Tokens > 0 && (!isFinite(st.Cost) || st.Cost <= 0) {
				hasZeroCostStratum = true
				break
			}
			if isValidCostStratum(st) {
				validTokens += st.Tokens
			}
		}
		if hasZeroCostStratum {
			// Zero recorded cost is not evidence of a free upstream: hold only this account.
			hadZeroCost = true
			acc.SuggestReason = "零成本日志不足以证明上游免费，保留当前优先级"
			continue
		}
		if validTokens == 0 {
			acc.SuggestReason = "没有共同模型及请求规模的成本样本，保留当前优先级"
			continue
		}
		if float64(validTokens) < .5*float64(acc.CostSnapshot.Tokens) {
			acc.SuggestReason = "共同比较样本覆盖不足50%，保留当前优先级"
			continue
		}
		filtered = append(filtered, acc)
	}
	if len(filtered) < 2 {
		if len(filtered) == 1 {
			if hadZeroCost {
				filtered[0].SuggestReason = "比较池存在零成本日志，保留当前优先级"
			} else {
				filtered[0].SuggestReason = "缺少可共同比较的同平台账号，保留当前优先级"
			}
		}
		return
	}

	var keys []string
	for len(filtered) >= 2 {
		var covered map[*reconcileAccount]int64
		var ok bool
		keys, covered, ok = commonComparableStrata(filtered)
		if ok {
			break
		}
		if len(filtered) == 2 {
			reason := "没有共同模型及请求规模的成本样本，保留当前优先级"
			if len(keys) > 0 {
				reason = "共同比较样本覆盖不足50%，保留当前优先级"
			}
			for _, acc := range filtered {
				acc.SuggestReason = reason
			}
			return
		}

		// Prune the single least-compatible outlier so comparable peers can still rank.
		worstIdx := 0
		worstPairs := len(filtered) + 1
		worstCompat := math.Inf(1)
		worstCoverRatio := math.Inf(1)
		for i, acc := range filtered {
			validPairs := 0
			compat := 0.0
			for j, peer := range filtered {
				if i == j {
					continue
				}
				var sharedI, sharedJ int64
				for k, stI := range acc.CostSnapshot.Strata {
					if !isValidCostStratum(stI) {
						continue
					}
					if stJ, exists := peer.CostSnapshot.Strata[k]; exists && isValidCostStratum(stJ) {
						sharedI += stI.Tokens
						sharedJ += stJ.Tokens
					}
				}
				ratioI := float64(sharedI) / float64(acc.CostSnapshot.Tokens)
				ratioJ := float64(sharedJ) / float64(peer.CostSnapshot.Tokens)
				if ratioI >= .5 && ratioJ >= .5 {
					validPairs++
				}
				compat += math.Min(ratioI, ratioJ)
			}
			coverRatio := 0.0
			if len(keys) > 0 {
				coverRatio = float64(covered[acc]) / float64(acc.CostSnapshot.Tokens)
			}
			betterToDrop := false
			switch {
			case validPairs != worstPairs:
				betterToDrop = validPairs < worstPairs
			case math.Abs(compat-worstCompat) > 1e-12:
				betterToDrop = compat < worstCompat
			case math.Abs(coverRatio-worstCoverRatio) > 1e-12:
				betterToDrop = coverRatio < worstCoverRatio
			case acc.CostSnapshot.Tokens != filtered[worstIdx].CostSnapshot.Tokens:
				betterToDrop = acc.CostSnapshot.Tokens < filtered[worstIdx].CostSnapshot.Tokens
			default:
				betterToDrop = acc.RemoteID > filtered[worstIdx].RemoteID
			}
			if i == 0 || betterToDrop {
				worstIdx = i
				worstPairs = validPairs
				worstCompat = compat
				worstCoverRatio = coverRatio
			}
		}
		dropped := filtered[worstIdx]
		if len(keys) > 0 && float64(covered[dropped]) < .5*float64(dropped.CostSnapshot.Tokens) {
			dropped.SuggestReason = "共同比较样本覆盖不足50%，保留当前优先级"
		} else {
			dropped.SuggestReason = "与同平台主流负载缺少共同成本样本，保留当前优先级"
		}
		filtered = append(filtered[:worstIdx], filtered[worstIdx+1:]...)
	}

	weights := map[string]float64{}
	totalWeight := 0.0
	for _, acc := range filtered {
		var commonTokens int64
		for _, key := range keys {
			commonTokens += acc.CostSnapshot.Strata[key].Tokens
		}
		for _, key := range keys {
			w := float64(acc.CostSnapshot.Strata[key].Tokens) / float64(commonTokens)
			weights[key] += w
			totalWeight += w
		}
	}
	values := make([]float64, 0, len(filtered))
	units := map[*reconcileAccount]float64{}
	for _, acc := range filtered {
		unit := 0.0
		var tokens int64
		for _, key := range keys {
			st := acc.CostSnapshot.Strata[key]
			unit += weights[key] / totalWeight * st.Cost / float64(st.Tokens) * 1e6
			tokens += st.Tokens
		}
		if !isFinite(unit) || unit <= 0 {
			return
		}
		units[acc] = unit
		values = append(values, unit)
		acc.SuggestReason = costReason(unit, float64(tokens)/float64(acc.CostSnapshot.Tokens))
	}
	median := medianFloat64(values)
	if median <= 0 {
		return
	}
	sort.Slice(filtered, func(i, j int) bool {
		if units[filtered[i]] == units[filtered[j]] {
			return filtered[i].RemoteID < filtered[j].RemoteID
		}
		return units[filtered[i]] < units[filtered[j]]
	})
	band := 0
	anchor := units[filtered[0]]
	for i, acc := range filtered {
		if i > 0 && units[acc] > anchor*(1+p.RelativeBand) {
			band++
			anchor = units[acc]
		}
		acc.CostBlocked = false
		acc.Scored = true
		acc.Score = 100 * units[acc] / median
		acc.SuggestBand = band
		acc.Desired = start + band*step
		acc.SuggestReason += fmt.Sprintf(" band=%d", band)
	}
}
