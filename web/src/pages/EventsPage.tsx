import { Activity, ChevronDown, ChevronLeft, ChevronRight, ListFilter, RefreshCw, Rows3, Search } from "lucide-react";
import { useCallback, useEffect, useMemo, useState } from "react";
import { api, errorMessage } from "../api";
import { formatFullDate } from "../lib";
import type { AuditEventPage } from "../types";
import { Badge, EmptyState, ErrorState, IconButton, Input, PageHeader, PageLoader, SelectMenu, cx } from "../components/ui";
import { eventActionName } from "./OverviewPage";

export function EventsPage() {
  const [eventPage, setEventPage] = useState<AuditEventPage | null>(null);
  const [error, setError] = useState("");
  const [search, setSearch] = useState("");
  const [outcome, setOutcome] = useState("all");
  const [expanded, setExpanded] = useState("");
  const [refreshing, setRefreshing] = useState(false);
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(50);

  const load = useCallback(async (quiet = false) => {
    if (!quiet) setEventPage(null);
    setError("");
    setRefreshing(true);
    try {
      const result = await api<AuditEventPage>(`/events?page=${page}&page_size=${pageSize}`);
      if (result.total_pages > 0 && result.page > result.total_pages) {
        setPage(result.total_pages);
        return;
      }
      setEventPage(result);
      setExpanded("");
    } catch (cause) {
      setError(errorMessage(cause));
    } finally {
      setRefreshing(false);
    }
  }, [page, pageSize]);

  useEffect(() => { void load(); }, [load]);

  const visible = useMemo(() => {
    const query = search.trim().toLowerCase();
    return (eventPage?.items ?? []).filter((event) => {
      if (outcome !== "all" && event.outcome !== outcome) return false;
      if (!query) return true;
      return [event.action, eventActionName(event.action), event.site_name, event.account_name, JSON.stringify(event.detail)]
        .some((value) => value.toLowerCase().includes(query));
    });
  }, [eventPage, outcome, search]);

  if (!eventPage && !error) return <PageLoader />;
  if (!eventPage) return <ErrorState message={error} retry={() => void load()} />;

  return (
    <div className="page">
      <PageHeader
        eyebrow="Audit"
        title="活动日志"
        description="站点、账号自动化与用户管理的审计记录"
        actions={<IconButton label="刷新日志" onClick={() => void load(true)} disabled={refreshing}><RefreshCw size={17} className={refreshing ? "spin" : undefined} /></IconButton>}
      />

      <div className="filter-bar events-filter">
        <div className="search-box"><Search size={16} /><Input value={search} onChange={(event) => setSearch(event.target.value)} placeholder="搜索当前页的操作或对象" aria-label="搜索当前页活动日志" /></div>
        <SelectMenu
          className="select-control-filter"
          label="当前页执行结果"
          icon={<ListFilter size={15} />}
          value={outcome}
          onChange={setOutcome}
          options={[
            { value: "all", label: "全部结果" },
            { value: "success", label: "成功" },
            { value: "failed", label: "失败" },
            { value: "skipped", label: "跳过" },
          ]}
        />
        <SelectMenu
          className="select-control-filter"
          label="每页数量"
          icon={<Rows3 size={15} />}
          value={String(pageSize)}
          onChange={(value) => { setPageSize(Number(value)); setPage(1); }}
          options={[25, 50, 100, 200].map((size) => ({ value: String(size), label: `每页 ${size} 条` }))}
        />
        <span className="result-count">当前页 {visible.length} / {eventPage.items.length} · 共 {eventPage.total} 条</span>
      </div>

      {visible.length === 0 ? (
        <section className="panel"><EmptyState title="暂无匹配活动" description={eventPage.total ? "调整搜索条件后重试。" : "执行操作后，审计记录会显示在这里。"} icon={<Activity size={21} />} /></section>
      ) : (
        <div className="events-table">
          <div className="events-head"><span>操作</span><span>对象</span><span>结果</span><span>时间</span><span /></div>
          {visible.map((event) => {
            const hasDetail = Object.keys(event.detail ?? {}).length > 0;
            const open = expanded === event.id;
            return (
              <div className={cx("event-entry", open && "event-entry-open")} key={event.id}>
                <div className="event-entry-main">
                  <div className="event-action"><span className={`event-indicator ${event.outcome}`} /><div><strong>{eventActionName(event.action)}</strong><small>{event.action}</small></div></div>
                  <div className="event-target"><strong>{event.account_name || event.site_name || "工作区"}</strong><span>{event.account_name && event.site_name ? event.site_name : "-"}</span></div>
                  <div><Badge tone={event.outcome === "success" ? "success" : event.outcome === "failed" ? "danger" : "warning"}>{event.outcome === "success" ? "成功" : event.outcome === "failed" ? "失败" : "跳过"}</Badge></div>
                  <time>{formatFullDate(event.created_at)}</time>
                  <IconButton label={open ? "收起详情" : "查看详情"} onClick={() => hasDetail && setExpanded(open ? "" : event.id)} disabled={!hasDetail}>{open ? <ChevronDown size={16} /> : <ChevronRight size={16} />}</IconButton>
                </div>
                {open ? <pre className="event-detail">{JSON.stringify(event.detail, null, 2)}</pre> : null}
              </div>
            );
          })}
        </div>
      )}

      <nav className="pagination-bar" aria-label="活动日志分页">
        <span>第 {eventPage.total_pages ? eventPage.page : 0} / {eventPage.total_pages} 页</span>
        <div>
          <IconButton label="上一页" disabled={!eventPage.has_previous || refreshing} onClick={() => setPage((current) => Math.max(1, current - 1))}>
            <ChevronLeft size={16} />
          </IconButton>
          <IconButton label="下一页" disabled={!eventPage.has_next || refreshing} onClick={() => setPage((current) => current + 1)}>
            <ChevronRight size={16} />
          </IconButton>
        </div>
      </nav>
    </div>
  );
}
