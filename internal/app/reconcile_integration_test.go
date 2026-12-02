package app

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/langrenjh-alt/S2AM-GO/internal/config"
	"github.com/langrenjh-alt/S2AM-GO/internal/database"
	"github.com/langrenjh-alt/S2AM-GO/internal/upstream"
)

// 与 API 验收脚本共用显式 QA 配置，始终创建独立数据库，不读取项目 .env。
func newRankingTestDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	adminURL := os.Getenv("S2AM_QA_POSTGRES_ADMIN_URL")
	if adminURL == "" {
		t.Skip("set S2AM_QA_POSTGRES_ADMIN_URL to run isolated PostgreSQL integration tests")
	}
	cfg, err := pgxpool.ParseConfig(adminURL)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ConnConfig.Database != "postgres" && cfg.ConnConfig.Database != "template1" {
		t.Fatal("QA administrative URL must target postgres or template1")
	}
	ctx := context.Background()
	admin, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(admin.Close)
	name := "s2am_qa_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec(ctx, "DROP DATABASE "+name); err != nil {
			t.Error(err)
		}
	})
	testConfig := cfg.Copy()
	testConfig.ConnConfig.Database = name
	pool, err := pgxpool.NewWithConfig(ctx, testConfig)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := database.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	return pool
}

func TestRankingObservationAndCacheFreshnessIntegration(t *testing.T) {
	pool := newRankingTestDB(t)
	ctx := context.Background()
	var writes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			http.Error(w, "sampling unavailable", http.StatusServiceUnavailable)
			return
		}
		writes.Add(1)
		var update upstream.AccountUpdate
		if err := json.NewDecoder(r.Body).Decode(&update); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		id, err := strconv.ParseInt(r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:], 10, 64)
		if err != nil || update.Priority == nil {
			t.Errorf("invalid update: %s %+v", r.URL.Path, update)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"id": id, "priority": *update.Priority, "name": "test"}})
	}))
	defer server.Close()
	application, err := New(config.Config{
		MasterKey: []byte("0123456789abcdef0123456789abcdef"), LogDir: t.TempDir(), AllowPrivateUpstreams: true,
	}, pool, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	ownerID, siteID := uuid.NewString(), uuid.NewString()
	firstID, secondID := uuid.NewString(), uuid.NewString()
	key, err := application.cipher.Encrypt("test-key", "site:"+siteID)
	if err != nil {
		t.Fatal(err)
	}
	exec := func(t *testing.T, sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(t, `INSERT INTO users(id,email,password_hash,role) VALUES($1,'ranking@test.invalid','unused','admin')`, ownerID)
	exec(t, `INSERT INTO sites(id,owner_id,name,base_url,api_key_ciphertext,score_normalization_enabled,score_observe_mode,
		rate_priority_weight,cache_rate_priority_weight,score_token_threshold,score_debounce_count,score_min_hold_seconds,cache_rate_window_seconds)
		VALUES($1,$2,'ranking test',$3,$4,true,true,100,40,10000,1,0,1800)`, siteID, ownerID, server.URL, key)
	exec(t, `INSERT INTO upstream_accounts(id,site_id,remote_id,name,platform,priority,rate_multiplier,priority_enabled,
		cache_rate,cache_rate_tokens,cache_rate_sampled_at) VALUES
		($1,$3,3241,'first','openai',1,0.04,true,0.62,100000,now()),
		($2,$3,2590,'second','openai',2,0.04,true,0.94,100000,now())`, firstID, secondID, siteID)
	readAccount := func(t *testing.T, id string) Account {
		t.Helper()
		account, err := scanAccount(pool.QueryRow(ctx, accountSelect+" WHERE a.id=$1", id))
		if err != nil {
			t.Fatal(err)
		}
		return account
	}

	t.Run("observation reports suggestions without writes", func(t *testing.T) {
		for run := 0; run < 2; run++ {
			result, err := application.reconcileSite(ctx, siteID, ownerID, "")
			if err != nil {
				t.Fatal(err)
			}
			if !result.ObserveMode || result.Evaluated != 2 || result.Suggested != 2 || result.Changed != 0 || result.Failed != 0 || writes.Load() != 0 {
				t.Fatalf("result=%+v writes=%d", result, writes.Load())
			}
			for index, id := range []string{firstID, secondID} {
				account := readAccount(t, id)
				if !account.ScoreObserveMode || !account.ScoreNormalizationEnabled || account.Priority != index+1 || account.ScoreSuggestPriority == nil || *account.ScoreSuggestPriority != 2-index {
					t.Fatalf("unexpected observation: %+v", account)
				}
			}
		}
	})

	t.Run("applying updates actual priorities", func(t *testing.T) {
		exec(t, `UPDATE sites SET score_observe_mode=false WHERE id=$1`, siteID)
		result, err := application.reconcileSite(ctx, siteID, ownerID, "")
		if err != nil {
			t.Fatal(err)
		}
		if result.ObserveMode || result.Changed != 2 || result.Suggested != 0 || result.Failed != 0 || writes.Load() != 2 {
			t.Fatalf("result=%+v writes=%d", result, writes.Load())
		}
		for index, id := range []string{firstID, secondID} {
			account := readAccount(t, id)
			if account.ScoreObserveMode || account.Priority != 2-index {
				t.Fatalf("unexpected applied account: %+v", account)
			}
		}
	})

	t.Run("failed sampling preserves real timestamp and clears missing samples", func(t *testing.T) {
		latest := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Microsecond)
		exec(t, `INSERT INTO account_cache_samples(account_id,site_id,sampled_at,input_tokens,cache_creation_tokens,cache_read_tokens)
			VALUES($1,$2,$3,10,0,90),($1,$2,$4,20,0,180)`, firstID, siteID, latest.Add(-30*time.Minute), latest)
		if err := application.sampleSiteCacheRates(ctx, siteID, ownerID); err != nil {
			t.Fatal(err)
		}
		account := readAccount(t, firstID)
		if account.CacheRateSampledAt == nil || !account.CacheRateSampledAt.Equal(latest) || account.CacheRate == nil || *account.CacheRate != 0.9 {
			t.Fatalf("old sample refreshed or lost: %+v", account)
		}
		missing := readAccount(t, secondID)
		if missing.CacheRate != nil || missing.CacheRateTokens != 0 || missing.CacheRateSampledAt != nil {
			t.Fatalf("missing samples marked fresh: %+v", missing)
		}
	})

	t.Run("idle low-cache account decays from last active sample instead of baseline amnesia", func(t *testing.T) {
		now := time.Now().UTC().Truncate(time.Microsecond)
		exec(t, `DELETE FROM account_cache_samples WHERE site_id=$1`, siteID)
		exec(t, `DELETE FROM account_score_state WHERE site_id=$1`, siteID)
		// firstID is currently active with 70% cache rate; secondID had 20% cache rate 90m ago and zero traffic since.
		// A 3rd peer at 80% makes the platform median baseline 75%, which would wrongly beat 70% if secondID suffered instant amnesia.
		thirdID := uuid.NewString()
		exec(t, `INSERT INTO upstream_accounts(id,site_id,remote_id,name,platform,priority,rate_multiplier,priority_enabled,
			cache_rate,cache_rate_tokens,cache_rate_sampled_at) VALUES($1,$2,2999,'third',' OpenAI ',3,0.04,true,0.80,100000,$3)`, thirdID, siteID, now)
		exec(t, `UPDATE upstream_accounts SET cache_rate=0.70,cache_rate_tokens=100000,cache_rate_sampled_at=$2,priority=2 WHERE id=$1`, firstID, now)
		exec(t, `UPDATE upstream_accounts SET cache_rate=NULL,cache_rate_tokens=0,cache_rate_sampled_at=NULL,priority=3 WHERE id=$1`, secondID)
		exec(t, `INSERT INTO account_cache_samples(account_id,site_id,sampled_at,input_tokens,cache_creation_tokens,cache_read_tokens) VALUES
			($1,$2,$3,10000,0,10000),
			($1,$2,$4,90000,0,30000),
			($1,$2,$5,90000,0,30000)`,
			secondID, siteID, now.Add(-2*time.Hour), now.Add(-90*time.Minute), now.Add(-5*time.Minute))

		result, err := application.reconcileSite(ctx, siteID, ownerID, "")
		if err != nil {
			t.Fatal(err)
		}
		if result.Failed != 0 {
			t.Fatalf("reconcile failed: %+v", result)
		}
		aFirst := readAccount(t, firstID)
		aSecond := readAccount(t, secondID)
		aThird := readAccount(t, thirdID)
		if aThird.Priority > aFirst.Priority || aFirst.Priority >= aSecond.Priority {
			t.Fatalf("idle low-cache account overtook active peer: third=%d first=%d second=%d reason=%v",
				aThird.Priority, aFirst.Priority, aSecond.Priority, aSecond.ScoreSuggestReason)
		}
	})
}
