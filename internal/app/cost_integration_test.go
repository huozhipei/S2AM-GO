package app

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/go-chi/chi/v5"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langrenjh-alt/S2AM-GO/internal/config"
	"github.com/langrenjh-alt/S2AM-GO/internal/upstream"
)

func TestCostAndTrialIntegration(t *testing.T) {
	pool := newRankingTestDB(t)
	ctx := context.Background()
	var mu sync.Mutex
	priorities := map[int64]int{3241: 1, 2590: 2}
	usage := map[int64][]upstream.CostUsage{}
	failUsage := false
	failUpdate := false
	writes := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/usage") {
			if failUsage {
				http.Error(w, "unavailable", 503)
				return
			}
			id, _ := strconv.ParseInt(r.URL.Query().Get("account_id"), 10, 64)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"items": usage[id], "total": len(usage[id])}})
			return
		}
		id, _ := strconv.ParseInt(r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:], 10, 64)
		if r.Method == http.MethodPut {
			if failUpdate {
				http.Error(w, "unavailable", 503)
				return
			}
			var u upstream.AccountUpdate
			if err := json.NewDecoder(r.Body).Decode(&u); err != nil || u.Priority == nil {
				http.Error(w, "invalid", 400)
				return
			}
			priorities[id] = *u.Priority
			writes++
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"id": id, "priority": priorities[id], "schedulable": true}})
	}))
	defer server.Close()
	cfg := config.Config{MasterKey: []byte("0123456789abcdef0123456789abcdef"), LogDir: t.TempDir(), AllowPrivateUpstreams: true}
	app, err := New(cfg, pool, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	owner, site := uuid.NewString(), uuid.NewString()
	key, err := app.cipher.Encrypt("test", "site:"+site)
	if err != nil {
		t.Fatal(err)
	}
	exec := func(t *testing.T, q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	p := RankingPolicy{CostEnabled: true}
	p.defaults()
	exec(t, `INSERT INTO users(id,email,password_hash,role) VALUES($1,'cost@test.invalid','unused','admin')`, owner)
	exec(t, `INSERT INTO sites(id,owner_id,name,base_url,api_key_ciphertext,ranking_policy,score_normalization_enabled,score_observe_mode,score_debounce_count,score_min_hold_seconds) VALUES($1,$2,'cost',$3,$4,$5,true,true,1,0)`, site, owner, server.URL, key, p)
	ids := map[int64]string{}
	addAccount := func(t *testing.T, remote int64, priority int) string {
		t.Helper()
		id := uuid.NewString()
		ids[remote] = id
		exec(t, `INSERT INTO upstream_accounts(id,site_id,remote_id,name,platform,priority,rate_multiplier,priority_enabled,health_enabled,health_state,schedulable) VALUES($1,$2,$3,'test','openai',$4,.04,true,true,'healthy',true)`, id, site, remote, priority)
		mu.Lock()
		priorities[remote] = priority
		mu.Unlock()
		return id
	}
	for _, remote := range []int64{3241, 2590} {
		addAccount(t, remote, priorities[remote])
		mu.Lock()
		for i := 0; i < 30; i++ {
			rate := .04
			if remote == 3241 {
				rate = .08
			}
			usage[remote] = append(usage[remote], upstream.CostUsage{ID: int64(i + 1), AccountID: remote, Model: "model", InputTokens: 10000, OutputTokens: 100, AccountStatsCost: float(.25), AccountRateMultiplier: float(rate), CreatedAt: time.Now().UTC().Add(-time.Duration(i+1) * time.Second)})
		}
		mu.Unlock()
	}
	t.Run("migration removes error ranking and site fields scan", func(t *testing.T) {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_schema='public' AND ((table_name='sites' AND column_name LIKE 'error_%') OR (table_name='upstream_accounts' AND column_name LIKE 'error_rate%'))`).Scan(&n); err != nil || n != 0 {
			t.Fatalf("error columns=%d err=%v", n, err)
		}
		got, err := app.getSite(ctx, site, owner)
		if err != nil || !got.RankingPolicy.CostEnabled {
			t.Fatalf("site=%+v err=%v", got, err)
		}
		encoded, _ := json.Marshal(got)
		if strings.Contains(string(encoded), "error_dimension") {
			t.Fatal("obsolete API field")
		}
	})
	t.Run("configuration API persists cost policy and removes error fields", func(t *testing.T) {
		policy := p
		input := siteInput{Name: "second site", BaseURL: server.URL + "/other", APIKey: "key", ScoreNormalizationEnabled: true, ScoreObserveMode: true, RankingPolicy: &policy}
		body, _ := json.Marshal(input)
		r := httptest.NewRequest(http.MethodPost, "/sites", bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r = r.WithContext(withIdentity(r.Context(), Identity{User: User{ID: owner}}))
		w := httptest.NewRecorder()
		if err := app.createSite(w, r); err != nil {
			t.Fatal(err)
		}
		var envelope struct {
			Data Site `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
			t.Fatal(err)
		}
		if !envelope.Data.RankingPolicy.CostEnabled {
			t.Fatalf("missing created policy: %s", w.Body.String())
		}
		// An older client omitting ranking_policy must preserve it on update.
		input.RankingPolicy = nil
		input.APIKey = ""
		input.Name = "updated"
		body, _ = json.Marshal(input)
		r = httptest.NewRequest(http.MethodPut, "/sites/"+envelope.Data.ID, bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		route := chi.NewRouteContext()
		route.URLParams.Add("siteID", envelope.Data.ID)
		r = r.WithContext(context.WithValue(withIdentity(r.Context(), Identity{User: User{ID: owner}}), chi.RouteCtxKey, route))
		w = httptest.NewRecorder()
		if err := app.updateSite(w, r); err != nil {
			t.Fatal(err)
		}
		got, err := app.getSite(ctx, envelope.Data.ID, owner)
		if err != nil || !got.RankingPolicy.CostEnabled || got.Name != "updated" {
			t.Fatalf("updated=%+v err=%v", got, err)
		}
		exec(t, `DELETE FROM sites WHERE id=$1`, got.ID)
	})
	t.Run("scheduler claims automatic cost sampling", func(t *testing.T) {
		exec(t, `UPDATE sites SET next_inventory_at=now()+interval '1 hour',next_cache_sample_at=now()+interval '1 hour',next_reconcile_at=now()+interval '1 hour',next_ranking_sample_at=now()-interval '1 second' WHERE id=$1`, site)
		scheduler := app.NewScheduler()
		task, err := scheduler.claim(ctx)
		if err != nil || task.Kind != "ranking-sample" || task.ID != site {
			t.Fatalf("task=%+v err=%v", task, err)
		}
		scheduler.execute(ctx, task)
		var sampled *time.Time
		var leased *time.Time
		if err := pool.QueryRow(ctx, `SELECT ranking_sample_at,ranking_sample_lease_until FROM sites WHERE id=$1`, site).Scan(&sampled, &leased); err != nil || sampled == nil || leased != nil {
			t.Fatalf("sampled=%v leased=%v err=%v", sampled, leased, err)
		}
	})
	t.Run("automatic sampling and observed cost ranks", func(t *testing.T) {
		if err := app.sampleRankingMetrics(ctx, site, owner); err != nil {
			t.Fatal(err)
		}
		// Repeated collection must not double-count spend in persisted trial samples.
		if err := app.sampleRankingMetrics(ctx, site, owner); err != nil {
			t.Fatal(err)
		}
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM account_cost_samples`).Scan(&n); err != nil || n != 60 {
			t.Fatalf("dedup count=%d err=%v", n, err)
		}
		result, err := app.reconcileSite(ctx, site, owner, "")
		if err != nil || result.Suggested != 2 || result.Changed != 0 {
			t.Fatalf("result=%+v err=%v", result, err)
		}
		mu.Lock()
		defer mu.Unlock()
		if writes != 0 {
			t.Fatal("observation wrote priorities")
		}
	})
	t.Run("automatic cost priorities and failure hold", func(t *testing.T) {
		exec(t, `UPDATE sites SET score_observe_mode=false WHERE id=$1`, site)
		result, err := app.reconcileSite(ctx, site, owner, "")
		if err != nil || result.Changed != 2 || result.Failed != 0 {
			t.Fatalf("result=%+v err=%v", result, err)
		}
		mu.Lock()
		if priorities[2590] != 1 || priorities[3241] != 2 {
			t.Errorf("bad cost rank %v", priorities)
		}
		failUsage = true
		before := writes
		mu.Unlock()
		if err := app.sampleRankingMetrics(ctx, site, owner); err == nil {
			t.Fatal("missing sampling error")
		}
		result, err = app.reconcileSite(ctx, site, owner, "")
		if err != nil || result.Changed != 0 {
			t.Fatalf("failed sample changed ranks: %+v %v", result, err)
		}
		mu.Lock()
		if writes != before {
			t.Error("failed sampling rewrote priority")
		}
		failUsage = false
		mu.Unlock()
		if err := app.sampleRankingMetrics(ctx, site, owner); err != nil {
			t.Fatal(err)
		}
	})
	p.TrialEnabled = true
	exec(t, `UPDATE sites SET ranking_policy=$2 WHERE id=$1`, site, p)
	nextRemote := int64(5000)
	for _, scenario := range []string{"timeout after restart", "disabled", "observe", "cost", "samples", "stale", "external change", "restore retry"} {
		t.Run(scenario, func(t *testing.T) {
			nextRemote++
			remote := nextRemote
			id := addAccount(t, remote, 9)
			exec(t, `UPDATE sites SET ranking_policy=$2,enabled=true,score_observe_mode=false,trial_last_started_at=NULL WHERE id=$1`, site, p)
			if err := app.sampleRankingMetrics(ctx, site, owner); err != nil {
				t.Fatal(err)
			}
			if err := app.checkAccountTrial(ctx, site); err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			if priorities[remote] != 0 {
				t.Errorf("trial not started: %v", priorities)
			}
			mu.Unlock()
			result, err := app.reconcileSite(ctx, site, owner, "")
			if err != nil {
				t.Fatal(err)
			}
			_ = result
			mu.Lock()
			if priorities[remote] != 0 {
				t.Error("reconcile overwrote active trial")
			}
			mu.Unlock()
			switch scenario {
			case "timeout after restart", "external change", "restore retry":
				exec(t, `UPDATE account_trial_state SET expires_at=now()-interval '1 second' WHERE account_id=$1`, id)
			case "disabled":
				exec(t, `UPDATE sites SET enabled=false WHERE id=$1`, site)
			case "observe":
				exec(t, `UPDATE sites SET score_observe_mode=true WHERE id=$1`, site)
			case "cost":
				exec(t, `INSERT INTO account_cost_samples(account_id,usage_id,sampled_at,stratum,tokens,input_tokens,cost,cost_source) VALUES($1,99,now(),'test',1,1,1,'account_stats_cost')`, id)
			case "samples":
				exec(t, `INSERT INTO account_cost_samples(account_id,usage_id,sampled_at,stratum,tokens,input_tokens,cost,cost_source) SELECT $1,n,now(),'test',10000,10000,0.0001,'account_stats_cost' FROM generate_series(1,20) n`, id)
			case "stale":
				exec(t, `UPDATE upstream_accounts SET cost_snapshot='{"coverage":"unavailable"}' WHERE id=$1`, id)
			}
			if scenario == "timeout after restart" {
				route := chi.NewRouteContext()
				route.URLParams.Add("siteID", site)
				r := httptest.NewRequest(http.MethodDelete, "/sites/"+site, nil)
				r = r.WithContext(context.WithValue(withIdentity(r.Context(), Identity{User: User{ID: owner}}), chi.RouteCtxKey, route))
				if err := app.deleteSite(httptest.NewRecorder(), r); err == nil {
					t.Fatal("deleted site with unrestored trial")
				}
			}
			want := 9
			if scenario == "external change" {
				mu.Lock()
				priorities[remote] = 7
				mu.Unlock()
				want = 7
			}
			if scenario == "restore retry" {
				mu.Lock()
				failUpdate = true
				mu.Unlock()
				if err := app.checkAccountTrial(ctx, site); err == nil {
					t.Fatal("expected restoration error")
				}
				mu.Lock()
				failUpdate = false
				mu.Unlock()
			}
			// A new application instance must recover the durable trial state.
			restarted, err := New(cfg, pool, slog.New(slog.NewTextHandler(io.Discard, nil)))
			if err != nil {
				t.Fatal(err)
			}
			if scenario == "disabled" {
				// Recovery remains scheduled even after the site is disabled.
				exec(t, `UPDATE sites SET next_trial_check_at=now()-interval '1 second' WHERE id=$1`, site)
				scheduler := restarted.NewScheduler()
				task, err := scheduler.claim(ctx)
				if err != nil || task.Kind != "trial-check" {
					t.Fatalf("disabled recovery task=%+v err=%v", task, err)
				}
				scheduler.execute(ctx, task)
			} else if err := restarted.checkAccountTrial(ctx, site); err != nil {
				t.Fatal(err)
			}
			var status string
			var actual int
			if err := pool.QueryRow(ctx, `SELECT t.status,a.priority FROM account_trial_state t JOIN upstream_accounts a ON a.id=t.account_id WHERE t.account_id=$1`, id).Scan(&status, &actual); err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			defer mu.Unlock()
			if status != "finished" || actual != want || priorities[remote] != want {
				t.Fatalf("status=%s local=%d remote=%d want=%d", status, actual, priorities[remote], want)
			}
		})
	}
	t.Run("failed trial start remains recoverable", func(t *testing.T) {
		id := addAccount(t, 5999, 9)
		exec(t, `UPDATE sites SET enabled=true,score_observe_mode=false,trial_last_started_at=NULL WHERE id=$1`, site)
		if err := app.sampleRankingMetrics(ctx, site, owner); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		failUpdate = true
		mu.Unlock()
		if err := app.checkAccountTrial(ctx, site); err == nil {
			t.Fatal("expected trial start error")
		}
		mu.Lock()
		failUpdate = false
		mu.Unlock()
		if err := app.checkAccountTrial(ctx, site); err != nil {
			t.Fatal(err)
		}
		var status string
		if err := pool.QueryRow(ctx, `SELECT status FROM account_trial_state WHERE account_id=$1`, id).Scan(&status); err != nil || status != "finished" {
			t.Fatalf("status=%s err=%v", status, err)
		}
		mu.Lock()
		defer mu.Unlock()
		if priorities[5999] != 9 {
			t.Fatal("original priority lost")
		}
	})
	t.Run("observation never starts trial", func(t *testing.T) {
		addAccount(t, 6000, 9)
		exec(t, `UPDATE sites SET enabled=true,score_observe_mode=true,trial_last_started_at=NULL WHERE id=$1`, site)
		if err := app.sampleRankingMetrics(ctx, site, owner); err != nil {
			t.Fatal(err)
		}
		if err := app.checkAccountTrial(ctx, site); err != nil {
			t.Fatal(err)
		}
		var active int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM account_trial_state WHERE status='active'`).Scan(&active); err != nil || active != 0 {
			t.Fatalf("active=%d err=%v", active, err)
		}
	})
}
