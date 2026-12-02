package app

import (
	"fmt"
	"time"
)

type RankingPolicy struct {
	CostEnabled          bool    `json:"cost_enabled"`
	WindowSeconds        int     `json:"window_seconds"`
	MinRequests          int     `json:"min_requests"`
	MinTokens            int64   `json:"min_tokens"`
	RelativeBand         float64 `json:"relative_band"`
	PageBudget           int     `json:"page_budget"`
	TrialEnabled         bool    `json:"trial_enabled"`
	TrialSeconds         int     `json:"trial_seconds"`
	TrialIntervalSeconds int     `json:"trial_interval_seconds"`
	TrialCostLimit       float64 `json:"trial_cost_limit"`
}

func (p *RankingPolicy) defaults() {
	if p.WindowSeconds == 0 {
		p.WindowSeconds = 1800
	}
	if p.MinRequests == 0 {
		p.MinRequests = 20
	}
	if p.MinTokens == 0 {
		p.MinTokens = 100000
	}
	if p.RelativeBand == 0 {
		p.RelativeBand = .02
	}
	if p.PageBudget == 0 {
		p.PageBudget = 20
	}
	if p.TrialSeconds == 0 {
		p.TrialSeconds = 60
	}
	if p.TrialIntervalSeconds == 0 {
		p.TrialIntervalSeconds = 1200
	}
	if p.TrialCostLimit == 0 {
		p.TrialCostLimit = .10
	}
}
func (p RankingPolicy) validate(norm bool) error {
	if (p.CostEnabled || p.TrialEnabled) && !norm {
		return fmt.Errorf("成本排序或账号试用需要启用综合评分")
	}
	if p.WindowSeconds < 300 || p.WindowSeconds > 86400 || p.MinRequests < 1 || p.MinRequests > 10000 || p.MinTokens < 1 || p.MinTokens > 10000000 || !isFinite(p.RelativeBand) || p.RelativeBand < 0 || p.RelativeBand > 1 || p.PageBudget < 1 || p.PageBudget > 200 {
		return fmt.Errorf("成本窗口、样本门槛、相对合档阈值或分页预算无效")
	}
	if p.TrialSeconds < 30 || p.TrialSeconds > 600 || p.TrialIntervalSeconds < 20*p.TrialSeconds || p.TrialIntervalSeconds > 86400 || !isFinite(p.TrialCostLimit) || p.TrialCostLimit <= 0 || p.TrialCostLimit > 100 {
		return fmt.Errorf("试用时长需为30至600秒，间隔至少为时长的20倍，费用停止阈值需大于0且不超过100")
	}
	return nil
}

type CostStratum struct {
	Requests int     `json:"requests"`
	Tokens   int64   `json:"tokens"`
	Cost     float64 `json:"cost"`
}
type CostSnapshot struct {
	Coverage    string                 `json:"coverage"`
	Message     string                 `json:"message,omitempty"`
	SampledAt   *time.Time             `json:"sampled_at,omitempty"`
	Requests    int                    `json:"requests"`
	InputTokens int64                  `json:"input_tokens"`
	Tokens      int64                  `json:"tokens"`
	Cost        float64                `json:"cost"`
	Strata      map[string]CostStratum `json:"strata,omitempty"`
}
