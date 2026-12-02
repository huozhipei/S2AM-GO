import {
  ArrowDownUp,
  CloudCog,
  ExternalLink,
  KeyRound,
  Pencil,
  Percent,
  Plus,
  RefreshCw,
  Server,
  SlidersHorizontal,
  Trash2,
  Unplug,
  Zap,
} from "lucide-react";
import { useCallback, useEffect, useState, type FormEvent } from "react";
import { api, errorMessage, json } from "../api";
import { formatDate } from "../lib";
import type { ReconcileResult, Site, SiteInput } from "../types";
import {
  Badge,
  Button,
  ConfirmDialog,
  EmptyState,
  ErrorState,
  Field,
  IconButton,
  Input,
  InlineAlert,
  Modal,
  PageHeader,
  PageLoader,
  Switch,
  useToast,
} from "../components/ui";

const newSite: SiteInput = {
  ranking_policy: { cost_enabled: false, window_seconds: 1800, min_requests: 20, min_tokens: 100000, relative_band: 0.02, page_budget: 20, trial_enabled: false, trial_seconds: 60, trial_interval_seconds: 1200, trial_cost_limit: 0.1 },
  name: "",
  base_url: "",
  api_key: "",
  enabled: true,
  inventory_interval_seconds: 300,
  priority_start: 1,
  priority_step: 1,
  reconcile_interval_seconds: 60,
  cache_rate_priority_enabled: false,
  cache_rate_window_seconds: 3600,
  rate_priority_weight: 1,
  cache_rate_priority_weight: 1,
  score_normalization_enabled: false,
  reference_rate: undefined,
  score_band_threshold: 0.05,
  score_debounce_count: 3,
  score_min_hold_seconds: 600,
  score_token_threshold: 10000,
  score_freshness_hours: 24,
  score_observe_mode: true,
};

function fromSite(site: Site): SiteInput {
  return {
    ranking_policy: site.ranking_policy ?? { ...newSite.ranking_policy },
    name: site.name,
    base_url: site.base_url,
    api_key: "",
    enabled: site.enabled,
    inventory_interval_seconds: site.inventory_interval_seconds,
    priority_start: site.priority_start,
    priority_step: site.priority_step,
    reconcile_interval_seconds: site.reconcile_interval_seconds,
    cache_rate_priority_enabled: site.cache_rate_priority_enabled,
    cache_rate_window_seconds: site.cache_rate_window_seconds,
    rate_priority_weight: site.rate_priority_weight,
    cache_rate_priority_weight: site.cache_rate_priority_weight,
    score_normalization_enabled: site.score_normalization_enabled,
    reference_rate: site.reference_rate,
    score_band_threshold: site.score_band_threshold,
    score_debounce_count: site.score_debounce_count,
    score_min_hold_seconds: site.score_min_hold_seconds,
    score_token_threshold: site.score_token_threshold,
    score_freshness_hours: site.score_freshness_hours,
    score_observe_mode: site.score_observe_mode,
  };
}

export function SitesPage() {
  const [sites, setSites] = useState<Site[] | null>(null);
  const [error, setError] = useState("");
  const [editor, setEditor] = useState<{ site: Site | null; values: SiteInput } | null>(null);
  const [deleting, setDeleting] = useState<Site | null>(null);
  const [saving, setSaving] = useState(false);
  const [busy, setBusy] = useState("");
  const { toast } = useToast();

  const load = useCallback(async () => {
    setError("");
    try {
      setSites(await api<Site[]>("/sites"));
    } catch (cause) {
      setError(errorMessage(cause));
    }
  }, []);

  useEffect(() => { void load(); }, [load]);

  async function saveSite(event: FormEvent) {
    event.preventDefault();
    if (!editor) return;
    const values = editor.values;
    if (!values.name.trim() || !values.base_url.trim() || (!editor.site && !values.api_key.trim())) {
      toast("请填写名称、地址和管理 API Key", "error");
      return;
    }
    setSaving(true);
    try {
      const saved = editor.site
        ? await api<Site>(`/sites/${editor.site.id}/`, { method: "PATCH", ...json(values) })
        : await api<Site>("/sites", { method: "POST", ...json(values) });
      setSites((current) => {
        if (!current) return [saved];
        return editor.site ? current.map((item) => item.id === saved.id ? saved : item) : [...current, saved];
      });
      setEditor(null);
      toast(editor.site ? "站点设置已保存" : "站点已添加，库存同步已开始", "success");
    } catch (cause) {
      toast(errorMessage(cause), "error");
    } finally {
      setSaving(false);
    }
  }

  async function runAction(site: Site, action: "test" | "sync" | "reconcile" | "cache-sample") {
    setBusy(`${site.id}:${action}`);
    try {
      const result = await api<Site | { healthy: boolean; groups: number; version?: string }>(`/sites/${site.id}/${action}`, { method: "POST" });
      if (action === "test") {
        const test = result as { groups: number; version?: string };
        toast(`连接正常，读取到 ${test.groups} 个分组${test.version ? ` · ${test.version}` : ""}`, "success");
        await load();
      } else if (action === "sync") {
        const updated = result as Site;
        setSites((current) => current?.map((item) => item.id === updated.id ? updated : item) ?? null);
        toast("账号与分组库存已同步", "success");
      } else if (action === "cache-sample") {
        const updated = result as Site;
        setSites((current) => current?.map((item) => item.id === updated.id ? updated : item) ?? null);
        toast("缓存率采样完成", "success");
      } else {
        const reconciled = result as unknown as ReconcileResult;
        const summary = reconciled.observe_mode
          ? `观察完成：检查 ${reconciled.evaluated} 个，${reconciled.suggested} 个建议优先级与当前不同，未回写优先级`
          : `排序完成：检查 ${reconciled.evaluated} 个，更新 ${reconciled.changed} 个`;
        toast(`${summary}${reconciled.failed ? `，失败 ${reconciled.failed} 个` : ""}`, reconciled.failed ? "info" : "success");
        await load();
      }
    } catch (cause) {
      toast(errorMessage(cause), "error");
      await load();
    } finally {
      setBusy("");
    }
  }

  async function toggleSite(site: Site, enabled: boolean) {
    setBusy(`${site.id}:toggle`);
    try {
      const updated = await api<Site>(`/sites/${site.id}/`, { method: "PATCH", ...json({ ...fromSite(site), enabled }) });
      setSites((current) => current?.map((item) => item.id === updated.id ? updated : item) ?? null);
      toast(enabled ? "站点自动化已启用" : "站点自动化已停用", "success");
    } catch (cause) {
      toast(errorMessage(cause), "error");
    } finally {
      setBusy("");
    }
  }

  async function deleteSite() {
    if (!deleting) return;
    setSaving(true);
    try {
      await api<void>(`/sites/${deleting.id}/`, { method: "DELETE" });
      setSites((current) => current?.filter((site) => site.id !== deleting.id) ?? null);
      setDeleting(null);
      toast("站点及其本地库存已删除", "success");
    } catch (cause) {
      toast(errorMessage(cause), "error");
    } finally {
      setSaving(false);
    }
  }

  if (!sites && !error) return <PageLoader />;
  if (!sites) return <ErrorState message={error} retry={() => void load()} />;

  return (
    <div className="page">
      <PageHeader
        eyebrow="Infrastructure"
        title="站点"
        description="管理当前用户拥有的 Sub2API 实例与库存同步策略"
        actions={<Button variant="primary" onClick={() => setEditor({ site: null, values: { ...newSite } })}><Plus size={16} />添加站点</Button>}
      />

      {error ? <InlineAlert message={error} action={<Button size="sm" onClick={() => void load()}>重试</Button>} /> : null}

      {sites.length === 0 ? (
        <section className="panel">
          <EmptyState
            title="还没有站点"
            description="添加 Sub2API 管理地址后即可同步账号与分组。"
            action={<Button variant="primary" onClick={() => setEditor({ site: null, values: { ...newSite } })}><Plus size={16} />添加站点</Button>}
            icon={<Server size={22} />}
          />
        </section>
      ) : (
        <div className="site-list">
          {sites.map((site) => {
            const state = connectionState(site.connection_state);
            return (
              <article className="site-card" key={site.id}>
                <div className="site-card-head">
                  <div className="site-main">
                    <div className="site-icon"><Server size={19} aria-hidden="true" /></div>
                    <div className="site-title">
                      <div>
                        <h2 title={site.name}>{site.name}</h2>
                        <Badge tone={state.tone}>{state.label}</Badge>
                        {!site.enabled ? <Badge>已停用</Badge> : null}
                      </div>
                      <a href={site.base_url} target="_blank" rel="noopener noreferrer" title={site.base_url}>
                        <span className="site-url-text">{site.base_url}</span>
                        <ExternalLink size={11} aria-hidden="true" />
                      </a>
                    </div>
                  </div>
                  <div className="site-card-tools">
                    <label className="site-toggle">
                      <Switch checked={site.enabled} onChange={(enabled) => void toggleSite(site, enabled)} label={`${site.enabled ? "停用" : "启用"}${site.name}`} disabled={busy.startsWith(site.id)} />
                      <span>{site.enabled ? "自动任务运行中" : "自动任务已停止"}</span>
                    </label>
                    <div className="site-actions">
                      <IconButton label="测试连接" onClick={() => void runAction(site, "test")} disabled={Boolean(busy)}>
                        <Zap size={16} className={busy === `${site.id}:test` ? "spin" : undefined} />
                      </IconButton>
                      <IconButton label="同步库存" onClick={() => void runAction(site, "sync")} disabled={Boolean(busy)}>
                        <RefreshCw size={16} className={busy === `${site.id}:sync` ? "spin" : undefined} />
                      </IconButton>
                      <IconButton label="执行优先级排序" onClick={() => void runAction(site, "reconcile")} disabled={Boolean(busy)}>
                        <ArrowDownUp size={16} className={busy === `${site.id}:reconcile` ? "spin" : undefined} />
                      </IconButton>
                      <IconButton label="采样缓存率" onClick={() => void runAction(site, "cache-sample")} disabled={Boolean(busy)}>
                        <Percent size={16} className={busy === `${site.id}:cache-sample` ? "spin" : undefined} />
                      </IconButton>
                      <IconButton label="编辑站点" onClick={() => setEditor({ site, values: fromSite(site) })}>
                        <Pencil size={16} />
                      </IconButton>
                      <IconButton label="删除站点" danger onClick={() => setDeleting(site)}>
                        <Trash2 size={16} />
                      </IconButton>
                    </div>
                  </div>
                </div>

                <div className="site-metrics">
                  <div><span>账号</span><strong>{site.account_count}</strong></div>
                  <div><span>已启用自动化</span><strong>{site.enabled_automation_count}</strong></div>
                  <div><span>上游版本</span><strong title={site.version_hint || undefined}>{site.version_hint || "-"}</strong></div>
                  <div><span>库存同步</span><time>{formatDate(site.last_inventory_at)}</time></div>
                  <div><span>优先级排序</span><time>{formatDate(site.last_reconcile_at)}</time></div>
                  {site.cache_rate_priority_enabled ? (
                    <div><span>缓存率采样</span><time>{formatDate(site.last_cache_sample_at)}</time></div>
                  ) : null}
                </div>

                {(site.ranking_policy?.cost_enabled || site.ranking_policy?.trial_enabled) ? <div className="site-metrics"><div><span>成本采样</span><time>{formatDate(site.ranking_sample_at)}</time></div><div><span>排序模式</span><strong>{site.ranking_policy.cost_enabled ? "账号成本" : "综合评分"}</strong></div></div> : null}
                {site.ranking_sample_error ? <div className="site-error" role="alert"><Unplug size={14} aria-hidden="true" /><span>{site.ranking_sample_error}</span></div> : null}
                {site.last_error ? (
                  <div className="site-error" role="alert">
                    <Unplug size={14} aria-hidden="true" />
                    <span>{site.last_error}</span>
                  </div>
                ) : null}
              </article>
            );
          })}
        </div>
      )}

      <Modal
        open={Boolean(editor)}
        title={editor?.site ? "编辑站点" : "添加站点"}
        description={editor?.site ? "留空 API Key 可保留原密钥" : "连接一个 Sub2API 管理端"}
        onClose={() => !saving && setEditor(null)}
        footer={
          <>
            <Button onClick={() => setEditor(null)} disabled={saving}>取消</Button>
            <Button variant="primary" type="submit" form="site-form" loading={saving}>{editor?.site ? "保存" : "添加站点"}</Button>
          </>
        }
      >
        {editor ? (
          <form id="site-form" className="form-stack" onSubmit={saveSite}>
            <div className="form-grid two">
              <Field label="站点名称" required>
                <Input value={editor.values.name} onChange={(event) => setEditor({ ...editor, values: { ...editor.values, name: event.target.value } })} maxLength={80} placeholder="生产站点" autoFocus />
              </Field>
              <Field label="状态">
                <div className="setting-inline"><span>{editor.values.enabled ? "启用自动任务" : "停止自动任务"}</span><Switch checked={editor.values.enabled} onChange={(enabled) => setEditor({ ...editor, values: { ...editor.values, enabled } })} label="启用站点" /></div>
              </Field>
            </div>
            <Field label="Sub2API 地址" hint="例如 https://sub.example.com，不要填写 API 路径" required>
              <Input type="url" value={editor.values.base_url} onChange={(event) => setEditor({ ...editor, values: { ...editor.values, base_url: event.target.value } })} placeholder="https://sub.example.com" />
            </Field>
            <Field label="管理 API Key" hint={editor.site ? "仅在需要轮换密钥时填写" : "密钥将使用主密钥加密后存储"} required={!editor.site}>
              <div className="input-prefix"><KeyRound size={15} aria-hidden="true" /><Input type="password" value={editor.values.api_key} onChange={(event) => setEditor({ ...editor, values: { ...editor.values, api_key: event.target.value } })} placeholder={editor.site ? "保持不变" : "sk-..."} autoComplete="new-password" /></div>
            </Field>

            <div className="form-divider"><CloudCog size={15} aria-hidden="true" /><span>调度参数</span></div>
            <div className="form-grid two">
              <Field label="库存同步间隔" hint="30 至 86400 秒">
                <NumberInput value={editor.values.inventory_interval_seconds} min={30} max={86400} onChange={(value) => setEditor({ ...editor, values: { ...editor.values, inventory_interval_seconds: value } })} />
              </Field>
              <Field label="优先级排序间隔" hint="10 至 86400 秒">
                <NumberInput value={editor.values.reconcile_interval_seconds} min={10} max={86400} onChange={(value) => setEditor({ ...editor, values: { ...editor.values, reconcile_interval_seconds: value } })} />
              </Field>
              <Field label="优先级起始值" hint="倍率最低的账号从此值开始">
                <NumberInput value={editor.values.priority_start} min={0} max={1_000_000} onChange={(value) => setEditor({ ...editor, values: { ...editor.values, priority_start: value } })} />
              </Field>
              <Field label="优先级步长" hint="数值越高，Sub2API 优先级越低">
                <NumberInput value={editor.values.priority_step} min={1} max={100_000} onChange={(value) => setEditor({ ...editor, values: { ...editor.values, priority_step: value } })} />
              </Field>
            </div>

            <div className="form-divider"><Percent size={15} aria-hidden="true" /><span>缓存率排序</span></div>
            <div className="setting-inline"><span>按近期缓存率影响优先级</span><Switch checked={editor.values.cache_rate_priority_enabled} onChange={(checked) => setEditor({ ...editor, values: { ...editor.values, cache_rate_priority_enabled: checked } })} label="启用缓存率排序" /></div>
            <Field label="统计窗口" hint="300 至 86400 秒，可直接选择 30 分钟或 1 小时">
              <div className="segmented" role="group" aria-label="缓存率统计窗口">
                <button type="button" className={editor.values.cache_rate_window_seconds === 1800 ? "active" : ""} aria-pressed={editor.values.cache_rate_window_seconds === 1800} onClick={() => setEditor({ ...editor, values: { ...editor.values, cache_rate_window_seconds: 1800 } })}>30 分钟</button>
                <button type="button" className={editor.values.cache_rate_window_seconds === 3600 ? "active" : ""} aria-pressed={editor.values.cache_rate_window_seconds === 3600} onClick={() => setEditor({ ...editor, values: { ...editor.values, cache_rate_window_seconds: 3600 } })}>1 小时</button>
                <button type="button" className={editor.values.cache_rate_window_seconds !== 1800 && editor.values.cache_rate_window_seconds !== 3600 ? "active" : ""} aria-pressed={editor.values.cache_rate_window_seconds !== 1800 && editor.values.cache_rate_window_seconds !== 3600} onClick={() => setEditor({ ...editor, values: { ...editor.values, cache_rate_window_seconds: editor.values.cache_rate_window_seconds === 1800 || editor.values.cache_rate_window_seconds === 3600 ? 7200 : editor.values.cache_rate_window_seconds } })}>自定义</button>
              </div>
            </Field>
            {editor.values.cache_rate_window_seconds !== 1800 && editor.values.cache_rate_window_seconds !== 3600 ? (
              <Field label="自定义窗口" hint="秒">
                <NumberInput value={editor.values.cache_rate_window_seconds} min={300} max={86400} onChange={(value) => setEditor({ ...editor, values: { ...editor.values, cache_rate_window_seconds: value } })} />
              </Field>
            ) : null}
            <div className="form-grid two">
              <Field label="倍率权重" hint="0 至 100，越大越偏向低倍率">
                <NumberInput value={editor.values.rate_priority_weight} min={0} max={100} step="any" onChange={(value) => setEditor({ ...editor, values: { ...editor.values, rate_priority_weight: value } })} />
              </Field>
              <Field label="缓存率权重" hint={editor.values.score_normalization_enabled ? "0 至 100，综合评分建议 0.2（倍率权重为 1 时）" : "0 至 100，越大越偏向高缓存率"}>
                <NumberInput value={editor.values.cache_rate_priority_weight} min={0} max={100} step="any" onChange={(value) => setEditor({ ...editor, values: { ...editor.values, cache_rate_priority_weight: value } })} />
              </Field>
            </div>

            <div className="form-divider"><SlidersHorizontal size={15} aria-hidden="true" /><span>综合评分（1a）</span></div>
            <div className="setting-inline">
              <span>启用归一化综合评分（按平台独立参考倍率 + 可信缓存率）</span>
              <Switch checked={editor.values.score_normalization_enabled}
                onChange={(checked) => setEditor({
                  ...editor,
                  values: {
                    ...editor.values,
                    score_normalization_enabled: checked,
                    cache_rate_priority_weight: checked && !editor.values.score_normalization_enabled && !editor.values.cache_rate_priority_enabled && editor.values.rate_priority_weight === 1 && editor.values.cache_rate_priority_weight === 1
                      ? 0.2
                      : editor.values.cache_rate_priority_weight,
                  },
                })}
                label="启用综合评分" />
            </div>
            {editor.values.score_normalization_enabled ? (
              <>
                <div className="setting-inline">
                  <span>观察模式（计算并展示建议优先级，不回写 Sub2API）</span>
                  <Switch checked={editor.values.score_observe_mode}
                    onChange={(checked) => setEditor({ ...editor, values: { ...editor.values, score_observe_mode: checked } })}
                    label="观察模式" />
                </div>
                <Field label="参考倍率" hint="留空则自动取当前账号池倍率中位数">
                  <Input type="number" value={editor.values.reference_rate ?? ""} min={0.001} step="any"
                    placeholder="自动（中位数）"
                    onChange={(e) => setEditor({ ...editor, values: { ...editor.values, reference_rate: e.target.value === "" ? undefined : Number(e.target.value) } })} />
                </Field>
                <div className="form-grid two">
                  <Field label="合档阈值" hint="评分差在此范围内视为同档，0 到 10">
                    <NumberInput value={editor.values.score_band_threshold} min={0} max={10} step="any"
                      onChange={(value) => setEditor({ ...editor, values: { ...editor.values, score_band_threshold: value } })} />
                  </Field>
                  <Field label="防抖次数" hint="连续 N 次跨档才生效，1 到 20">
                    <NumberInput value={editor.values.score_debounce_count} min={1} max={20}
                      onChange={(value) => setEditor({ ...editor, values: { ...editor.values, score_debounce_count: value } })} />
                  </Field>
                  <Field label="最短保持时间" hint="优先级变更后至少保持的秒数">
                    <NumberInput value={editor.values.score_min_hold_seconds} min={0} max={86400}
                      onChange={(value) => setEditor({ ...editor, values: { ...editor.values, score_min_hold_seconds: value } })} />
                  </Field>
                  <Field label="样本 Token 门槛" hint="达到此 token 量才视为满置信度">
                    <NumberInput value={editor.values.score_token_threshold} min={0} max={10000000}
                      onChange={(value) => setEditor({ ...editor, values: { ...editor.values, score_token_threshold: value } })} />
                  </Field>
                  <Field label="新鲜度衰减时间" hint="小时，超过此时长缓存置信度衰减为 0">
                    <NumberInput value={editor.values.score_freshness_hours} min={0} max={720} step="any"
                      onChange={(value) => setEditor({ ...editor, values: { ...editor.values, score_freshness_hours: value } })} />
                  </Field>
                </div>
              </>
            ) : null}


            <div className="form-divider"><SlidersHorizontal size={15} aria-hidden="true" /><span>账号成本排序</span></div>
            <div className="setting-inline"><span>按可比较的账号账面成本排序</span><Switch
              checked={editor.values.ranking_policy.cost_enabled}
              onChange={(checked) => setEditor({
                ...editor,
                values: {
                  ...editor.values,
                  score_normalization_enabled: checked || editor.values.score_normalization_enabled,
                  cache_rate_priority_weight: checked && !editor.values.score_normalization_enabled && !editor.values.cache_rate_priority_enabled && editor.values.rate_priority_weight === 1 && editor.values.cache_rate_priority_weight === 1
                    ? 0.2
                    : editor.values.cache_rate_priority_weight,
                  ranking_policy: { ...editor.values.ranking_policy, cost_enabled: checked },
                },
              })}
              label="启用成本排序" /></div>
            <p className="field-hint">按相同模型、服务等级、请求规模与输出占比构建共同成本篮子，计算 COALESCE(account_stats_cost, total_cost) × account_rate_multiplier。缺乏共同样本或零成本的离群账号仅单独保留原优先级，不会阻塞同平台其余账号排序。</p>
            <div className="form-grid two">
              <Field label="成本统计窗口（秒）" hint="300 至 86400">
                <NumberInput value={editor.values.ranking_policy.window_seconds} min={300} max={86400} onChange={(value) => setEditor({ ...editor, values: { ...editor.values, ranking_policy: { ...editor.values.ranking_policy, window_seconds: value } } })} />
              </Field>
              <Field label="最少请求数" hint="与 Token 门槛同时满足">
                <NumberInput value={editor.values.ranking_policy.min_requests} min={1} max={10000} onChange={(value) => setEditor({ ...editor, values: { ...editor.values, ranking_policy: { ...editor.values.ranking_policy, min_requests: value } } })} />
              </Field>
              <Field label="最少输入及缓存 Token">
                <NumberInput value={editor.values.ranking_policy.min_tokens} min={1} max={10000000} onChange={(value) => setEditor({ ...editor, values: { ...editor.values, ranking_policy: { ...editor.values.ranking_policy, min_tokens: value } } })} />
              </Field>
              <Field label="成本合档比例" hint="0.02 表示与本档最低成本相差不超过 2% 时并列">
                <NumberInput value={editor.values.ranking_policy.relative_band} min={0.001} max={1} step="any" onChange={(value) => setEditor({ ...editor, values: { ...editor.values, ranking_policy: { ...editor.values.ranking_policy, relative_band: value } } })} />
              </Field>
              <Field label="成本采样分页预算" hint="每账号最多页数，每页100条；窗口不完整时不更新成本排名">
                <NumberInput value={editor.values.ranking_policy.page_budget} min={1} max={200} onChange={(value) => setEditor({ ...editor, values: { ...editor.values, ranking_policy: { ...editor.values.ranking_policy, page_budget: value } } })} />
              </Field>
            </div>
            <div className="form-divider"><SlidersHorizontal size={15} aria-hidden="true" /><span>低样本账号限时试用</span></div>
            <div className="setting-inline"><span>自动安排健康账号试用</span><Switch checked={editor.values.ranking_policy.trial_enabled}
              onChange={(checked) => setEditor({
                ...editor,
                values: {
                  ...editor.values,
                  score_normalization_enabled: checked || editor.values.score_normalization_enabled,
                  cache_rate_priority_weight: checked && !editor.values.score_normalization_enabled && !editor.values.cache_rate_priority_enabled && editor.values.rate_priority_weight === 1 && editor.values.cache_rate_priority_weight === 1
                    ? 0.2
                    : editor.values.cache_rate_priority_weight,
                  ranking_policy: { ...editor.values.ranking_policy, trial_enabled: checked },
                },
              })}
              label="启用限时试用" /></div>
            <p className="field-hint">每站点同时最多试用一个低样本账号，将其临时优先级设为0，结束后恢复。仅限测活正常、开启自动排序且未启用分组保护的账号，每账号最多一次。观察模式不启动试用。配置的试用时长与间隔之比不超过5%，不保证5%的请求流量；会话粘性和上游调度仍然有效。</p>
            <p className="field-hint">费用阈值是按采样检查的停止条件，不是硬预算；在途请求可能继续计费。服务停机或上游不可达会延迟恢复，重启后会继续恢复。</p>
            <div className="form-grid two">
              <Field label="单次试用时长（秒）" hint="30 至 600">
                <NumberInput value={editor.values.ranking_policy.trial_seconds} min={30} max={600} onChange={(value) => setEditor({ ...editor, values: { ...editor.values, ranking_policy: { ...editor.values.ranking_policy, trial_seconds: value } } })} />
              </Field>
              <Field label="站点试用间隔（秒）" hint="至少为试用时长的20倍">
                <NumberInput value={editor.values.ranking_policy.trial_interval_seconds} min={600} max={86400} onChange={(value) => setEditor({ ...editor, values: { ...editor.values, ranking_policy: { ...editor.values.ranking_policy, trial_interval_seconds: value } } })} />
              </Field>
              <Field label="单次试用费用停止阈值（美元）" hint="账号账面成本，默认 $0.10">
                <NumberInput value={editor.values.ranking_policy.trial_cost_limit} min={0.001} max={100} step="any" onChange={(value) => setEditor({ ...editor, values: { ...editor.values, ranking_policy: { ...editor.values.ranking_policy, trial_cost_limit: value } } })} />
              </Field>
            </div>
          </form>
        ) : null}
      </Modal>

      <ConfirmDialog
        open={Boolean(deleting)}
        title="删除站点"
        description={`确定删除“${deleting?.name ?? ""}”吗？本地账号库存和配置也会被删除，上游 Sub2API 数据不会受到影响。`}
        confirmLabel="删除站点"
        danger
        loading={saving}
        onConfirm={() => void deleteSite()}
        onClose={() => setDeleting(null)}
      />
    </div>
  );
}

function NumberInput({ value, onChange, min, max, step }: { value: number; onChange: (value: number) => void; min: number; max: number; step?: string }) {
  return <Input type="number" value={value} min={min} max={max} step={step} onChange={(event) => onChange(Number(event.target.value))} />;
}

function connectionState(state: string): { label: string; tone: "neutral" | "success" | "warning" | "danger" } {
  if (state === "healthy") return { label: "连接正常", tone: "success" };
  if (state === "auth_error") return { label: "认证失败", tone: "danger" };
  if (state === "unreachable") return { label: "无法连接", tone: "danger" };
  return { label: "等待检测", tone: "neutral" };
}
