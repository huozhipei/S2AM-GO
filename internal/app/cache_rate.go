package app

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/langrenjh-alt/S2AM-GO/internal/upstream"
)

const (
	defaultCacheRateWindowSeconds        = 3600
	minCacheRateWindowSeconds            = 300
	maxCacheRateWindowSeconds            = 86400
	maxPriorityWeight                    = 100
	defaultNormalizedCachePriorityWeight = 0.2
	cacheSampleInterval                  = 60 * time.Second
	cacheSampleMinGap                    = 20 * time.Second
	cacheSampleConcurrency               = 8
	cacheSampleTimeout                   = 15 * time.Second
	cacheSampleLookbackFactor            = 2
	cacheSampleRetention                 = 48 * time.Hour
)

func normalizePlatformKey(platform string) string {
	return strings.ToLower(strings.TrimSpace(platform))
}

type reconcilePlanOptions struct {
	Policy         RankingPolicy
	Start          int
	Step           int
	CacheEnabled   bool
	RateWeight     float64
	CacheWeight    float64
	NormEnabled    bool
	ReferenceRate  *float64
	BandThreshold  float64
	DebounceCount  int
	MinHoldSeconds int
	TokenThreshold int64
	FreshnessHours float64
	ObserveMode    bool
}

type cacheSample struct {
	AccountID string
	At        time.Time
	Input     int64
	Creation  int64
	Read      int64
}

type cacheRateSnapshot struct {
	Rate      *float64
	Tokens    int64
	SampledAt time.Time
}

func cacheRateFromSamples(samples []cacheSample, now time.Time, window time.Duration) (float64, int64, bool) {
	if len(samples) == 0 || window <= 0 {
		return 0, 0, false
	}
	sorted := append([]cacheSample(nil), samples...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].At.Before(sorted[j].At) })
	latest := sorted[len(sorted)-1]
	cutoff := now.Add(-window)
	anchor := sorted[0]
	for _, sample := range sorted {
		if !sample.At.After(cutoff) {
			anchor = sample
		}
	}
	useCumulative := latest.At.Equal(anchor.At) || latest.Input < anchor.Input || latest.Creation < anchor.Creation || latest.Read < anchor.Read
	var input, creation, read int64
	if useCumulative {
		input, creation, read = latest.Input, latest.Creation, latest.Read
	} else {
		input = latest.Input - anchor.Input
		creation = latest.Creation - anchor.Creation
		read = latest.Read - anchor.Read
	}
	input = max64(input, 0)
	creation = max64(creation, 0)
	read = max64(read, 0)
	denom := input + creation + read
	if denom <= 0 {
		return 0, 0, false
	}
	return float64(read) / float64(denom), denom, true
}

func assignWeightedPriorities(sortable []*reconcileAccount, start, step int, rateWeight, cacheWeight float64) {
	if len(sortable) == 0 {
		return
	}
	cacheSum := 0.0
	cacheCount := 0
	for _, account := range sortable {
		if account.CacheRate != nil && isFinite(*account.CacheRate) {
			cacheSum += clampUnit(*account.CacheRate)
			cacheCount++
		}
	}
	meanCache := 0.0
	if cacheCount > 0 {
		meanCache = cacheSum / float64(cacheCount)
	}
	type scored struct {
		account *reconcileAccount
		score   float64
	}
	scoredAccounts := make([]scored, 0, len(sortable))
	for _, account := range sortable {
		cacheRate := meanCache
		if account.CacheRate != nil && isFinite(*account.CacheRate) {
			cacheRate = clampUnit(*account.CacheRate)
		}
		score := rateWeight*(*account.Rate) + cacheWeight*(1-cacheRate)
		scoredAccounts = append(scoredAccounts, scored{account: account, score: score})
	}
	sort.SliceStable(scoredAccounts, func(i, j int) bool {
		if scoredAccounts[i].score == scoredAccounts[j].score {
			return scoredAccounts[i].account.RemoteID < scoredAccounts[j].account.RemoteID
		}
		return scoredAccounts[i].score < scoredAccounts[j].score
	})
	rank := -1
	previous := 0.0
	for index, item := range scoredAccounts {
		if index == 0 || math.Abs(item.score-previous) > 1e-9 {
			rank++
			previous = item.score
		}
		item.account.Desired = start + rank*step
	}
}

func medianFloat64(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	n := len(sorted)
	if n%2 == 1 {
		return sorted[n/2]
	}
	return (sorted[n/2-1] + sorted[n/2]) / 2
}

func assignNormalizedPriorities(sortable []*reconcileAccount, start, step int, opts reconcilePlanOptions) {
	if len(sortable) == 0 {
		return
	}

	// 1. 同平台缓存率基线（同平台中位数，不足 3 个扩展到全站点；平台名忽略大小写与首尾空白）
	platformRates := make(map[string][]float64)
	allRates := make([]float64, 0, len(sortable))
	for _, a := range sortable {
		if a.CacheRate != nil && isFinite(*a.CacheRate) && a.CacheRateTokens >= opts.TokenThreshold/4 {
			key := normalizePlatformKey(a.Platform)
			platformRates[key] = append(platformRates[key], clampUnit(*a.CacheRate))
			allRates = append(allRates, clampUnit(*a.CacheRate))
		}
	}
	globalBaseline := 0.5
	if len(allRates) > 0 {
		globalBaseline = medianFloat64(allRates)
	}
	platformBaseline := func(platformKey string) float64 {
		rates := platformRates[platformKey]
		if len(rates) >= 3 {
			return medianFloat64(rates)
		}
		return globalBaseline
	}

	// 2. 按平台独立计算参考倍率并从起始优先级独立编排档位，避免不同平台倍率量级互相稀释或串档
	platformGroups := make(map[string][]*reconcileAccount)
	platformKeys := make([]string, 0)
	for _, a := range sortable {
		key := normalizePlatformKey(a.Platform)
		if _, exists := platformGroups[key]; !exists {
			platformKeys = append(platformKeys, key)
		}
		platformGroups[key] = append(platformGroups[key], a)
	}
	sort.Strings(platformKeys)

	now := time.Now().UTC()
	for _, key := range platformKeys {
		assignNormalizedPlatformGroup(platformGroups[key], start, step, opts, platformBaseline(key), now)
	}
}

func assignNormalizedPlatformGroup(group []*reconcileAccount, start, step int, opts reconcilePlanOptions, baseline float64, now time.Time) {
	if len(group) == 0 {
		return
	}

	var refRate float64
	if opts.ReferenceRate != nil && isFinite(*opts.ReferenceRate) && *opts.ReferenceRate > 0 {
		refRate = *opts.ReferenceRate
	} else {
		rates := make([]float64, 0, len(group))
		for _, a := range group {
			if a.Rate != nil && isFinite(*a.Rate) && *a.Rate > 0 {
				rates = append(rates, *a.Rate)
			}
		}
		if len(rates) > 0 {
			refRate = medianFloat64(rates)
		}
	}
	if refRate <= 0 {
		// 无法计算正参考倍率（如全为 0 倍率）时回退加权逻辑，并同步填充档位供防抖与观察模式使用
		assignWeightedPriorities(group, start, step, opts.RateWeight, opts.CacheWeight)
		for _, a := range group {
			band := 0
			if step > 0 && a.Desired >= start {
				band = (a.Desired - start) / step
			}
			a.Scored = true
			a.SuggestBand = band
			a.SuggestReason = fmt.Sprintf("rate=%.4f/ref=fallback band=%d", *a.Rate, band)
		}
		return
	}

	type scored struct {
		account *reconcileAccount
		score   float64
	}
	items := make([]scored, 0, len(group))
	for _, a := range group {
		confidence := 0.0
		observedCache := baseline
		if a.CacheRate != nil && isFinite(*a.CacheRate) {
			observedCache = clampUnit(*a.CacheRate)
			tokenConf := 0.0
			if opts.TokenThreshold <= 0 {
				if a.CacheRateTokens > 0 {
					tokenConf = 1.0
				}
			} else {
				tokenConf = math.Min(float64(a.CacheRateTokens)/float64(opts.TokenThreshold), 1.0)
			}
			freshnessConf := 0.0
			if a.CacheRateSampledAt != nil {
				if opts.FreshnessHours <= 0 {
					freshnessConf = 1.0
				} else {
					hoursSince := now.Sub(*a.CacheRateSampledAt).Hours()
					freshnessConf = math.Max(1-hoursSince/opts.FreshnessHours, 0)
				}
			}
			confidence = math.Min(tokenConf, freshnessConf)
		}
		effectiveCache := confidence*observedCache + (1-confidence)*baseline

		normalizedRate := *a.Rate / refRate
		score := opts.RateWeight*normalizedRate + opts.CacheWeight*(1-effectiveCache)

		a.Scored = true
		a.Score = score
		a.SuggestReason = fmt.Sprintf("rate=%.4f/ref=%.4f norm=%.4f cache=%.4f(conf=%.2f)", *a.Rate, refRate, normalizedRate, effectiveCache, confidence)

		items = append(items, scored{account: a, score: score})
	}

	sort.SliceStable(items, func(i, j int) bool {
		// 阈值仅用于排序后的分档，不能参与比较，否则会破坏传递性。
		if items[i].score == items[j].score {
			return items[i].account.RemoteID < items[j].account.RemoteID
		}
		return items[i].score < items[j].score
	})

	band := 0
	prevScore := items[0].score
	for idx, item := range items {
		if idx > 0 && math.Abs(item.score-prevScore) > opts.BandThreshold {
			band++
			prevScore = item.score
		}
		item.account.SuggestBand = band
		item.account.SuggestReason += fmt.Sprintf(" band=%d", band)
		item.account.Desired = start + band*step
	}
}

func clampUnit(value float64) float64 {
	if value < 0 {
		return 0
	}
	if value > 1 {
		return 1
	}
	return value
}

func max64(value, floor int64) int64 {
	if value < floor {
		return floor
	}
	return value
}

func (a *App) sampleSiteCacheRates(ctx context.Context, siteID, ownerFilter string) error {
	return a.sampleCacheRates(ctx, siteID, ownerFilter, "", false)
}

func (a *App) sampleCacheRates(ctx context.Context, siteID, ownerFilter, accountID string, force bool) error {
	site, err := a.siteSecret(ctx, siteID, ownerFilter)
	if err != nil {
		return err
	}
	var windowSeconds int
	if err := a.db.QueryRow(ctx, `SELECT cache_rate_window_seconds FROM sites WHERE id=$1`, siteID).Scan(&windowSeconds); err != nil {
		return err
	}
	if windowSeconds < minCacheRateWindowSeconds {
		windowSeconds = defaultCacheRateWindowSeconds
	}
	rows, err := a.db.Query(ctx, `
		SELECT a.id,a.remote_id
		FROM upstream_accounts a
		WHERE a.site_id=$1 AND a.deleted_at IS NULL
		  AND ($2='' OR a.id=$2::uuid)
		  AND ($3 OR a.priority_enabled)
		ORDER BY a.remote_id`, siteID, accountID, force || accountID != "")
	if err != nil {
		return err
	}
	type sampleTarget struct {
		ID       string
		RemoteID int64
	}
	targets := make([]sampleTarget, 0)
	for rows.Next() {
		var target sampleTarget
		if err := rows.Scan(&target.ID, &target.RemoteID); err != nil {
			rows.Close()
			return err
		}
		targets = append(targets, target)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	statsByAccount := make(map[string]upstream.AccountUsageStats, len(targets))
	if len(targets) > 0 {
		client, err := a.sub2Client(site)
		if err != nil {
			return err
		}
		var mu sync.Mutex
		var wg sync.WaitGroup
		sem := make(chan struct{}, cacheSampleConcurrency)
		for _, target := range targets {
			target := target
			wg.Add(1)
			go func() {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
				case <-ctx.Done():
					return
				}
				defer func() { <-sem }()
				requestCtx, cancel := context.WithTimeout(ctx, cacheSampleTimeout)
				defer cancel()
				stats, err := client.AccountUsageStats(requestCtx, target.RemoteID)
				if err != nil {
					a.logger.Warn("cache rate sample failed", slog.String("site_id", siteID), slog.Int64("remote_id", target.RemoteID), slog.Any("error", err))
					return
				}
				mu.Lock()
				statsByAccount[target.ID] = stats
				mu.Unlock()
			}()
		}
		wg.Wait()
	}

	now := time.Now().UTC()
	for _, target := range targets {
		stats, ok := statsByAccount[target.ID]
		if !ok {
			continue
		}
		if !force {
			var lastAt time.Time
			err := a.db.QueryRow(ctx, `
				SELECT sampled_at FROM account_cache_samples
				WHERE account_id=$1 ORDER BY sampled_at DESC LIMIT 1`, target.ID).Scan(&lastAt)
			if err == nil && now.Sub(lastAt) < cacheSampleMinGap {
				continue
			}
		}
		if _, err := a.db.Exec(ctx, `
			INSERT INTO account_cache_samples(account_id,site_id,sampled_at,input_tokens,cache_creation_tokens,cache_read_tokens)
			VALUES($1,$2,$3,$4,$5,$6)`, target.ID, siteID, now, stats.TotalInputTokens, stats.TotalCacheCreationTokens, stats.TotalCacheReadTokens); err != nil {
			return err
		}
	}

	snapshots, err := a.computeSiteCacheRates(ctx, siteID, time.Duration(windowSeconds)*time.Second, now)
	if err != nil {
		return err
	}
	for _, target := range targets {
		snapshot, ok := snapshots[target.ID]
		if !ok {
			if _, err := a.db.Exec(ctx, `UPDATE upstream_accounts SET cache_rate=NULL,cache_rate_tokens=0,cache_rate_sampled_at=NULL,updated_at=now() WHERE id=$1`, target.ID); err != nil {
				return err
			}
			continue
		}
		if _, err := a.db.Exec(ctx, `UPDATE upstream_accounts SET cache_rate=$2,cache_rate_tokens=$3,cache_rate_sampled_at=$4,updated_at=now() WHERE id=$1`, target.ID, snapshot.Rate, snapshot.Tokens, snapshot.SampledAt); err != nil {
			return err
		}
	}
	_, _ = a.db.Exec(ctx, `UPDATE sites SET last_cache_sample_at=$2,next_cache_sample_at=$2+interval '60 seconds',cache_sample_lease_until=NULL,updated_at=now() WHERE id=$1`, siteID, now)
	return nil
}

func (a *App) computeSiteCacheRates(ctx context.Context, siteID string, window time.Duration, now time.Time) (map[string]cacheRateSnapshot, error) {
	lookback := window * cacheSampleLookbackFactor
	if lookback < window {
		lookback = window
	}
	rows, err := a.db.Query(ctx, `
		SELECT account_id::text,sampled_at,input_tokens,cache_creation_tokens,cache_read_tokens
		FROM account_cache_samples
		WHERE site_id=$1 AND sampled_at>=$2
		ORDER BY account_id,sampled_at`, siteID, now.Add(-lookback))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	grouped := make(map[string][]cacheSample)
	for rows.Next() {
		var sample cacheSample
		if err := rows.Scan(&sample.AccountID, &sample.At, &sample.Input, &sample.Creation, &sample.Read); err != nil {
			return nil, err
		}
		grouped[sample.AccountID] = append(grouped[sample.AccountID], sample)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	result := make(map[string]cacheRateSnapshot, len(grouped))
	for accountID, samples := range grouped {
		result[accountID] = cacheSnapshotFromSamples(samples, now, window)
	}
	return result, nil
}

// cacheSnapshotFromSamples 保留真实样本时间；重算或采样失败不能刷新旧数据的新鲜度。
func cacheSnapshotFromSamples(samples []cacheSample, now time.Time, window time.Duration) cacheRateSnapshot {
	var snapshot cacheRateSnapshot
	for _, sample := range samples {
		if sample.At.After(snapshot.SampledAt) {
			snapshot.SampledAt = sample.At
		}
	}
	if rate, tokens, ok := cacheRateFromSamples(samples, now, window); ok {
		snapshot.Rate = &rate
		snapshot.Tokens = tokens
	}
	return snapshot
}

// lastActiveCacheSnapshotFromSamples 在当前统计窗口无新增流量时，定位最近一次真实发生
// token 变动的采样时刻并还原当时的窗口缓存率，使低档位闲置账号按新鲜度平滑衰减，
// 避免窗口一过立刻“失忆”回弹到基线而反超正在承接流量的正常账号。
func lastActiveCacheSnapshotFromSamples(samples []cacheSample, now time.Time, window, maxAge time.Duration) (cacheRateSnapshot, bool) {
	if len(samples) == 0 || window <= 0 {
		return cacheRateSnapshot{}, false
	}
	sorted := append([]cacheSample(nil), samples...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].At.Before(sorted[j].At) })

	lastActiveIdx := -1
	for i := len(sorted) - 1; i >= 0; i-- {
		cur := sorted[i]
		curTotal := max64(cur.Input, 0) + max64(cur.Creation, 0) + max64(cur.Read, 0)
		if i == 0 {
			if curTotal > 0 {
				lastActiveIdx = 0
			}
			break
		}
		prev := sorted[i-1]
		increased := cur.Input > prev.Input || cur.Creation > prev.Creation || cur.Read > prev.Read
		resetWithTraffic := (cur.Input < prev.Input || cur.Creation < prev.Creation || cur.Read < prev.Read) && curTotal > 0
		if increased || resetWithTraffic {
			lastActiveIdx = i
			break
		}
	}
	if lastActiveIdx < 0 {
		return cacheRateSnapshot{}, false
	}
	activeAt := sorted[lastActiveIdx].At
	if maxAge > 0 && now.Sub(activeAt) > maxAge {
		return cacheRateSnapshot{}, false
	}
	rate, tokens, ok := cacheRateFromSamples(sorted[:lastActiveIdx+1], activeAt, window)
	if !ok {
		return cacheRateSnapshot{}, false
	}
	return cacheRateSnapshot{Rate: &rate, Tokens: tokens, SampledAt: activeAt}, true
}

func (a *App) applyDecayingCacheRates(ctx context.Context, siteID string, accounts []reconcileAccount, window time.Duration, freshnessHours float64, now time.Time) {
	if window <= 0 || freshnessHours <= 0 || len(accounts) == 0 {
		return
	}
	missingIdx := make(map[string]int)
	accountIDs := make([]string, 0)
	for i := range accounts {
		if accounts[i].PriorityEnabled && accounts[i].CacheRate == nil && accounts[i].ID != "" {
			missingIdx[accounts[i].ID] = i
			accountIDs = append(accountIDs, accounts[i].ID)
		}
	}
	if len(accountIDs) == 0 {
		return
	}
	maxAge := time.Duration(freshnessHours * float64(time.Hour))
	if maxAge > cacheSampleRetention {
		maxAge = cacheSampleRetention
	}
	lookback := maxAge + window
	rows, err := a.db.Query(ctx, `
		SELECT account_id::text,sampled_at,input_tokens,cache_creation_tokens,cache_read_tokens
		FROM account_cache_samples
		WHERE site_id=$1 AND account_id=ANY($2::uuid[]) AND sampled_at>=$3
		ORDER BY account_id,sampled_at`, siteID, accountIDs, now.Add(-lookback))
	if err != nil {
		return
	}
	defer rows.Close()
	grouped := make(map[string][]cacheSample, len(accountIDs))
	for rows.Next() {
		var s cacheSample
		if err := rows.Scan(&s.AccountID, &s.At, &s.Input, &s.Creation, &s.Read); err != nil {
			return
		}
		grouped[s.AccountID] = append(grouped[s.AccountID], s)
	}
	if rows.Err() != nil {
		return
	}
	for id, samples := range grouped {
		idx, ok := missingIdx[id]
		if !ok {
			continue
		}
		if snap, valid := lastActiveCacheSnapshotFromSamples(samples, now, window, maxAge); valid && snap.Rate != nil {
			rate := *snap.Rate
			sampledAt := snap.SampledAt
			accounts[idx].CacheRate = &rate
			accounts[idx].CacheRateTokens = snap.Tokens
			accounts[idx].CacheRateSampledAt = &sampledAt
		}
	}
}
