package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/langrenjh-alt/S2AM-GO/internal/upstream"
)

type TrialState struct {
	Status    string     `json:"status,omitempty"`
	StartedAt *time.Time `json:"started_at,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	Reason    string     `json:"reason,omitempty"`
}

// Serialize S2AM's remote priority writers. Session lock is released on every exit.
func (a *App) lockSiteRanking(ctx context.Context, siteID string) (func(), error) {
	// A dedicated connection avoids exhausting the query pool while holding locks.
	conn, err := pgx.ConnectConfig(ctx, a.db.Config().ConnConfig.Copy())
	if err != nil {
		return nil, err
	}
	var locked bool
	if err = conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtextextended($1,419))`, siteID).Scan(&locked); err != nil || !locked {
		_ = conn.Close(ctx)
		if err != nil {
			return nil, err
		}
		return nil, &apiError{Status: http.StatusConflict, Code: "RANKING_BUSY", Message: "该站点排序正在执行，请稍后重试"}
	}
	return func() {
		releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		// Closing the session releases all of its advisory locks, including on errors.
		_ = conn.Close(releaseCtx)
	}, nil
}

// Trials are bounded priority windows, NOT a precise traffic percentage or hard spend cap.
func (a *App) checkAccountTrial(ctx context.Context, siteID string) (resultErr error) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	defer func() {
		finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_, _ = a.db.Exec(finishCtx, `UPDATE sites SET trial_check_lease_until=NULL,next_trial_check_at=now()+interval '5 seconds' WHERE id=$1`, siteID)
	}()
	unlock, err := a.lockSiteRanking(ctx, siteID)
	if err != nil {
		return err
	}
	defer unlock()
	site, err := a.siteSecret(ctx, siteID, "")
	if err != nil {
		return err
	}
	var p RankingPolicy
	var norm, observe bool
	var lastStarted *time.Time
	if err = a.db.QueryRow(ctx, `SELECT ranking_policy,score_normalization_enabled,score_observe_mode,trial_last_started_at FROM sites WHERE id=$1`, siteID).Scan(&p, &norm, &observe, &lastStarted); err != nil {
		return err
	}
	p.defaults()
	client, err := a.sub2Client(site)
	if err != nil {
		return err
	}
	var id, status string
	var remoteID int64
	var original, trial int
	var started, expires time.Time
	err = a.db.QueryRow(ctx, `SELECT t.account_id::text,a.remote_id,t.status,t.original_priority,t.trial_priority,t.started_at,t.expires_at FROM account_trial_state t JOIN upstream_accounts a ON a.id=t.account_id WHERE t.site_id=$1 AND t.status IN ('active','restoring')`, siteID).Scan(&id, &remoteID, &status, &original, &trial, &started, &expires)
	if err == nil {
		var eligible bool
		var snapshot CostSnapshot
		if err = a.db.QueryRow(ctx, `SELECT (deleted_at IS NULL AND priority_enabled AND health_enabled AND health_state='healthy' AND schedulable AND NOT managed_hold AND NOT guard_enabled AND NOT guard_holding),cost_snapshot FROM upstream_accounts WHERE id=$1`, id).Scan(&eligible, &snapshot); err != nil {
			return err
		}
		var requests int
		var input int64
		var cost float64
		if err = a.db.QueryRow(ctx, `SELECT count(*),COALESCE(sum(input_tokens),0),COALESCE(sum(cost),0) FROM account_cost_samples WHERE account_id=$1 AND sampled_at>=$2`, id, started).Scan(&requests, &input, &cost); err != nil {
			return err
		}
		reason := ""
		switch {
		case status == "restoring":
			reason = "重试恢复优先级"
		case !site.Enabled || !norm || observe || !p.TrialEnabled:
			reason = "试用已停用"
		case !eligible:
			reason = "账号不再满足试用条件"
		case time.Now().After(expires):
			reason = "试用时间结束"
		case cost >= p.TrialCostLimit:
			reason = "达到费用停止阈值"
		case requests >= p.MinRequests && input >= p.MinTokens:
			reason = "达到试用样本门槛"
		case snapshot.Coverage != "ok" || snapshot.SampledAt == nil || time.Since(*snapshot.SampledAt) > 2*time.Minute:
			reason = "成本采样不可用"
		}
		if reason == "" {
			return nil
		}
		if _, err = a.db.Exec(ctx, `UPDATE account_trial_state SET status='restoring',reason=$2,updated_at=now() WHERE account_id=$1`, id, reason); err != nil {
			return err
		}
		remote, err := client.GetAccount(ctx, remoteID)
		if err != nil {
			return err
		}
		if remote.Priority == trial {
			remote, err = client.UpdateAccount(ctx, remoteID, upstream.AccountUpdate{Priority: &original})
			if err != nil {
				return err
			}
			if remote.Priority != original {
				return fmt.Errorf("upstream did not restore trial priority")
			}
		} else {
			reason += "；优先级已被外部修改，保留外部值"
		}
		tx, err := a.db.Begin(ctx)
		if err != nil {
			return err
		}
		defer tx.Rollback(ctx)
		if _, err = tx.Exec(ctx, `UPDATE upstream_accounts SET priority=$2,updated_at=now() WHERE id=$1`, id, remote.Priority); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE account_trial_state SET status='finished',finished_at=now(),reason=$2,updated_at=now() WHERE account_id=$1`, id, reason); err != nil {
			return err
		}
		if err = tx.Commit(ctx); err != nil {
			return err
		}
		_ = a.audit(ctx, site.OwnerID, "", siteID, id, "account.trial.finish", "success", map[string]any{"reason": reason, "priority": remote.Priority})
		return nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if !site.Enabled || !norm || observe || !p.TrialEnabled || (lastStarted != nil && time.Since(*lastStarted) < time.Duration(p.TrialIntervalSeconds)*time.Second) {
		return nil
	}
	// One attempt per account. No repeated trials for consistently low-volume accounts.
	// Guard-enabled accounts are excluded so a trial cannot bypass group protection.
	rows, err := a.db.Query(ctx, `SELECT a.id::text,a.remote_id,a.cost_snapshot FROM upstream_accounts a
 WHERE a.site_id=$1 AND a.deleted_at IS NULL AND a.priority_enabled AND a.health_enabled AND a.health_state='healthy'
 AND a.schedulable AND NOT a.managed_hold AND NOT a.guard_enabled AND NOT a.guard_holding
 AND NOT EXISTS(SELECT 1 FROM account_trial_state t WHERE t.account_id=a.id)
 ORDER BY a.created_at,a.remote_id`, siteID)
	if err != nil {
		return err
	}
	type candidate struct {
		id     string
		remote int64
		s      CostSnapshot
	}
	var candidates []candidate
	for rows.Next() {
		var c candidate
		if err = rows.Scan(&c.id, &c.remote, &c.s); err != nil {
			rows.Close()
			return err
		}
		candidates = append(candidates, c)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	for _, c := range candidates {
		if c.s.Coverage != "ok" || c.s.SampledAt == nil || time.Since(*c.s.SampledAt) > 2*time.Minute || (c.s.Requests >= p.MinRequests && c.s.InputTokens >= p.MinTokens) {
			continue
		}
		remote, err := client.GetAccount(ctx, c.remote)
		if err != nil {
			return err
		}
		if !remote.Schedulable || remote.Priority <= 0 {
			continue
		}
		// Durable intent precedes remote mutation: a crash after PUT still leaves a restoration record.
		now := time.Now().UTC()
		expires := now.Add(time.Duration(p.TrialSeconds) * time.Second)
		tx, err := a.db.Begin(ctx)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO account_trial_state(account_id,site_id,status,original_priority,trial_priority,started_at,expires_at,reason) VALUES($1,$2,'active',$3,0,$4,$5,'低样本账号限时试用')`, c.id, siteID, remote.Priority, now, expires)
		if err == nil {
			_, err = tx.Exec(ctx, `UPDATE sites SET trial_last_started_at=$2 WHERE id=$1`, siteID, now)
		}
		if err == nil {
			err = tx.Commit(ctx)
		} else {
			_ = tx.Rollback(ctx)
		}
		if err != nil {
			return err
		}
		priority := 0
		updated, err := client.UpdateAccount(ctx, c.remote, upstream.AccountUpdate{Priority: &priority})
		if err != nil || updated.Priority != priority {
			_, _ = a.db.Exec(ctx, `UPDATE account_trial_state SET status='restoring',reason='试用写入失败，检查并恢复',updated_at=now() WHERE account_id=$1`, c.id)
			if err != nil {
				return err
			}
			return fmt.Errorf("upstream did not persist trial priority")
		}
		if _, err = a.db.Exec(ctx, `UPDATE upstream_accounts SET priority=0,updated_at=now() WHERE id=$1`, c.id); err != nil {
			return err
		}
		_ = a.audit(ctx, site.OwnerID, "", siteID, c.id, "account.trial.start", "success", map[string]any{"expires_at": expires, "restore_priority": remote.Priority})
		return nil
	}
	return nil
}
