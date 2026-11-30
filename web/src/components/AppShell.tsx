import {
  Activity,
  ArrowUpRight,
  BellRing,
  ChevronRight,
  Database,
  ExternalLink,
  Github,
  LayoutDashboard,
  Layers3,
  LogOut,
  Menu,
  Moon,
  Tag,
  Server,
  Sun,
  UsersRound,
  X,
} from "lucide-react";
import * as PopoverPrimitive from "@radix-ui/react-popover";
import { useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import { Link, NavLink, useLocation } from "react-router-dom";
import { api } from "../api";
import type { User, VersionStatus } from "../types";
import { cx, IconButton, useOverlayFocus } from "./ui";

interface AppShellProps {
  user: User;
  dark: boolean;
  onToggleTheme: () => void;
  onLogout: () => void;
  children: ReactNode;
}

interface NavItem {
  to: string;
  label: string;
  description: string;
  icon: typeof LayoutDashboard;
  end?: boolean;
}

const workspaceLinks: NavItem[] = [
  { to: "/", label: "总览", description: "运行健康与近期活动", icon: LayoutDashboard, end: true },
  { to: "/sites", label: "站点", description: "Sub2API 实例与同步策略", icon: Server },
  { to: "/accounts", label: "账号", description: "探测、倍率与优先级", icon: Database },
  { to: "/groups", label: "分组", description: "分组倍率规则", icon: Layers3 },
];

const operationLinks: NavItem[] = [
  { to: "/alerts", label: "余额预警", description: "低余额企业微信通知", icon: BellRing },
  { to: "/events", label: "活动日志", description: "审计记录与保留策略", icon: Activity },
];

export function AppShell({ user, dark, onToggleTheme, onLogout, children }: AppShellProps) {
  const [mobile, setMobile] = useState(() => window.matchMedia("(max-width: 1024px)").matches);
  const [mobileOpen, setMobileOpen] = useState(false);
  const [accountOpen, setAccountOpen] = useState(false);
  const [versionStatus, setVersionStatus] = useState<VersionStatus | null>(null);
  const location = useLocation();
  const sidebarRef = useRef<HTMLElement>(null);

  const adminLinks: NavItem[] = user.role === "admin"
    ? [{ to: "/users", label: "用户", description: "成员、角色与访问", icon: UsersRound }]
    : [];
  const allLinks = [...workspaceLinks, ...operationLinks, ...adminLinks];
  const current = allLinks.find((link) => link.to === "/" ? location.pathname === "/" : location.pathname.startsWith(link.to));
  const roleLabel = user.role === "admin" ? "管理员" : "用户";

  const closeMobileNav = useCallback(() => setMobileOpen(false), []);

  useEffect(() => { closeMobileNav(); }, [location.pathname, closeMobileNav]);

  useEffect(() => {
    const media = window.matchMedia("(max-width: 1024px)");
    const onChange = () => {
      setMobile(media.matches);
      setMobileOpen(false);
    };
    media.addEventListener("change", onChange);
    return () => media.removeEventListener("change", onChange);
  }, []);

  useEffect(() => {
    if (!mobileOpen) return;
    setAccountOpen(false);
    const previous = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    return () => { document.body.style.overflow = previous; };
  }, [mobileOpen]);

  useOverlayFocus(mobile && mobileOpen, sidebarRef, closeMobileNav);

  useEffect(() => {
    let active = true;
    void api<VersionStatus>("/version")
      .then((status) => {
        if (active) setVersionStatus(status);
      })
      .catch(() => undefined);
    return () => { active = false; };
  }, []);

  const renderLink = ({ to, label, description, icon: Icon, end }: NavItem) => (
    <li key={to}>
      <NavLink
        to={to}
        end={end}
        className={({ isActive }) => cx("nav-link", isActive && "nav-link-active")}
        title={description}
        onClick={closeMobileNav}
      >
        <Icon size={17} strokeWidth={1.9} aria-hidden="true" />
        <span>{label}</span>
      </NavLink>
    </li>
  );

  return (
    <div className="app-shell">
      <a className="skip-link" href="#main-content">跳到主要内容</a>
      <aside
        id="workspace-navigation"
        ref={sidebarRef}
        className={cx("sidebar", mobileOpen && "sidebar-open")}
        aria-label="侧边导航"
        role={mobile && mobileOpen ? "dialog" : undefined}
        aria-modal={mobile && mobileOpen ? true : undefined}
        inert={mobile && !mobileOpen}
        tabIndex={-1}
      >
        <div className="sidebar-head">
          <Brand />
          <IconButton label="关闭导航" className="sidebar-close" onClick={closeMobileNav}>
            <X size={17} />
          </IconButton>
        </div>

        <nav className="sidebar-nav" aria-label="主导航">
          <div className="nav-section">
            <p className="nav-section-label">工作区</p>
            <ul className="nav-list">{workspaceLinks.map(renderLink)}</ul>
          </div>
          <div className="nav-section">
            <p className="nav-section-label">运营</p>
            <ul className="nav-list">{operationLinks.map(renderLink)}</ul>
          </div>
          {adminLinks.length > 0 && (
            <div className="nav-section">
              <p className="nav-section-label">管理</p>
              <ul className="nav-list">{adminLinks.map(renderLink)}</ul>
            </div>
          )}
        </nav>

        <div className="sidebar-foot">
          {versionStatus && (
            <a
              className="sidebar-version"
              href={versionStatus.update_available && versionStatus.release_url
                ? versionStatus.release_url
                : `${versionStatus.repository_url}/releases`}
              target="_blank"
              rel="noopener noreferrer"
              title={`提交 ${versionStatus.commit} · 构建时间 ${versionStatus.build_time}`}
            >
              <span><small>版本</small><strong>{versionStatus.current_version}</strong></span>
              {versionStatus.update_available && versionStatus.latest_version
                ? <span className="sidebar-update">可更新<ArrowUpRight size={12} /></span>
                : <span className="sidebar-update" style={{ color: "var(--faint)" }}>更新日志</span>}
            </a>
          )}
          <a
            className="sidebar-link"
            href="https://github.com/langrenjh-alt/S2AM-GO"
            target="_blank"
            rel="noopener noreferrer"
            title="在 GitHub 查看项目"
          >
            <Github size={16} aria-hidden="true" />
            <span>GitHub 仓库</span>
            <ExternalLink size={12} style={{ marginLeft: "auto", color: "var(--faint)" }} aria-hidden="true" />
          </a>
        </div>
      </aside>

      {mobileOpen && <div className="scrim" onClick={closeMobileNav} aria-hidden="true" />}

      <div className="main-column" inert={mobile && mobileOpen}>
        <header className="topbar">
          <button
            type="button"
            className="icon-button topbar-menu"
            aria-label="打开导航"
            aria-expanded={mobileOpen}
            aria-controls="workspace-navigation"
            onClick={() => setMobileOpen(true)}
          >
            <Menu size={18} />
          </button>
          <nav className="topbar-crumbs" aria-label="当前位置">
            <Link to="/">控制台</Link>
            {current && current.to !== "/" ? (
              <>
                <ChevronRight size={13} aria-hidden="true" />
                <strong>{current.label}</strong>
              </>
            ) : (
              <>
                <ChevronRight size={13} aria-hidden="true" />
                <strong>总览</strong>
              </>
            )}
          </nav>

          <div className="topbar-actions">
            <a
              className="icon-button topbar-github"
              href="https://github.com/langrenjh-alt/S2AM-GO"
              target="_blank"
              rel="noopener noreferrer"
              aria-label={versionStatus?.update_available ? `发现新版本 ${versionStatus.latest_version ?? ""}` : "GitHub 仓库"}
              title="GitHub 仓库"
            >
              <Github size={17} aria-hidden="true" />
              {versionStatus?.update_available && <span className="topbar-dot" aria-hidden="true" />}
            </a>
            <button
              type="button"
              className="icon-button"
              onClick={onToggleTheme}
              aria-label={dark ? "切换到浅色模式" : "切换到深色模式"}
              title={dark ? "切换到浅色模式" : "切换到深色模式"}
            >
              {dark ? <Sun size={17} aria-hidden="true" /> : <Moon size={17} aria-hidden="true" />}
            </button>
            <span className="topbar-divider" aria-hidden="true" />
            <PopoverPrimitive.Root open={accountOpen} onOpenChange={setAccountOpen}>
              <PopoverPrimitive.Trigger asChild>
                <button className="account-trigger" type="button" aria-label={`账户：${user.email}，${roleLabel}`}>
                  <span className="avatar" aria-hidden="true">{user.email.slice(0, 1).toUpperCase()}</span>
                  <span>
                    <strong title={user.email}>{user.email}</strong>
                    <small>{roleLabel}</small>
                  </span>
                </button>
              </PopoverPrimitive.Trigger>
              <PopoverPrimitive.Portal>
                <PopoverPrimitive.Content
                  className="account-menu"
                  align="end"
                  sideOffset={8}
                  collisionPadding={12}
                >
                  <div className="account-menu-profile">
                    <span className="avatar" aria-hidden="true">{user.email.slice(0, 1).toUpperCase()}</span>
                    <span>
                      <strong title={user.email}>{user.email}</strong>
                      <small>{roleLabel}</small>
                    </span>
                  </div>
                  <div className="account-menu-sep" />
                  {versionStatus && (
                    <a
                      className="account-menu-link"
                      href={versionStatus.update_available && versionStatus.release_url
                        ? versionStatus.release_url
                        : `${versionStatus.repository_url}/releases`}
                      target="_blank"
                      rel="noopener noreferrer"
                      title={`提交 ${versionStatus.commit} · 构建时间 ${versionStatus.build_time}`}
                    >
                      <Tag size={15} aria-hidden="true" />
                      <span>版本 {versionStatus.current_version}</span>
                      {versionStatus.update_available && versionStatus.latest_version
                        ? <small style={{ color: "var(--danger)" }}>可更新</small>
                        : <ExternalLink size={12} style={{ marginLeft: "auto" }} aria-hidden="true" />}
                    </a>
                  )}
                  <button className="account-menu-logout" type="button" onClick={onLogout}>
                    <LogOut size={15} aria-hidden="true" />
                    <span>退出登录</span>
                  </button>
                </PopoverPrimitive.Content>
              </PopoverPrimitive.Portal>
            </PopoverPrimitive.Root>
          </div>
        </header>

        <main id="main-content" className="main-content" tabIndex={-1}>{children}</main>
      </div>
    </div>
  );
}

function Brand() {
  return (
    <Link className="brand" to="/" aria-label="S2AM-GO 总览" title="S2AM-GO">
      <span className="brand-mark"><span /></span>
      <span>
        <span className="brand-name">S2AM<span>-GO</span></span>
        <span className="brand-sub">Account automation</span>
      </span>
    </Link>
  );
}
