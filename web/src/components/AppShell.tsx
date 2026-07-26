import {
  Activity,
  Database,
  LayoutDashboard,
  Layers3,
  LogOut,
  Menu,
  Moon,
  Server,
  Sun,
  UsersRound,
  X,
} from "lucide-react";
import { useEffect, useState, type ReactNode } from "react";
import { NavLink, useLocation } from "react-router-dom";
import type { User } from "../types";
import { cx, IconButton } from "./ui";

interface AppShellProps {
  user: User;
  dark: boolean;
  onToggleTheme: () => void;
  onLogout: () => void;
  children: ReactNode;
}

const commonLinks = [
  { to: "/", label: "总览", icon: LayoutDashboard, end: true },
  { to: "/sites", label: "站点", icon: Server },
  { to: "/accounts", label: "账号", icon: Database },
  { to: "/groups", label: "分组", icon: Layers3 },
  { to: "/events", label: "活动日志", icon: Activity },
];

export function AppShell({ user, dark, onToggleTheme, onLogout, children }: AppShellProps) {
  const [mobileOpen, setMobileOpen] = useState(false);
  const location = useLocation();
  const links = user.role === "admin"
    ? [...commonLinks, { to: "/users", label: "用户", icon: UsersRound }]
    : commonLinks;

  useEffect(() => setMobileOpen(false), [location.pathname]);

  const navigation = (
    <nav className="nav-list" aria-label="主导航">
      {links.map(({ to, label, icon: Icon, ...link }) => (
        <NavLink
          to={to}
          end={"end" in link ? link.end : false}
          className={({ isActive }) => cx("nav-link", isActive && "nav-link-active")}
          key={to}
        >
          <Icon size={17} strokeWidth={1.8} />
          <span>{label}</span>
        </NavLink>
      ))}
    </nav>
  );

  return (
    <div className="app-shell">
      <aside className="sidebar">
        <Brand />
        <div className="nav-label">工作区</div>
        {navigation}
        <div className="sidebar-spacer" />
        <div className="sidebar-user">
          <div className="avatar">{user.email.slice(0, 1).toUpperCase()}</div>
          <div className="sidebar-user-copy">
            <strong title={user.email}>{user.email}</strong>
            <span>{user.role === "admin" ? "管理员" : "用户"}</span>
          </div>
          <IconButton label="退出登录" onClick={onLogout}><LogOut size={16} /></IconButton>
        </div>
        <button className="theme-button" type="button" onClick={onToggleTheme}>
          {dark ? <Sun size={16} /> : <Moon size={16} />}
          <span>{dark ? "切换至浅色" : "切换至暗色"}</span>
        </button>
      </aside>

      <header className="mobile-header">
        <Brand compact />
        <div className="mobile-header-actions">
          <IconButton label={dark ? "切换至浅色" : "切换至暗色"} onClick={onToggleTheme}>
            {dark ? <Sun size={17} /> : <Moon size={17} />}
          </IconButton>
          <IconButton label="打开导航" onClick={() => setMobileOpen(true)}><Menu size={19} /></IconButton>
        </div>
      </header>

      <main className="main-content">{children}</main>

      {mobileOpen ? (
        <div className="mobile-nav-layer" role="presentation" onMouseDown={(event) => event.target === event.currentTarget && setMobileOpen(false)}>
          <aside className="mobile-nav" aria-label="移动导航">
            <div className="mobile-nav-head">
              <Brand />
              <IconButton label="关闭导航" onClick={() => setMobileOpen(false)}><X size={18} /></IconButton>
            </div>
            <div className="nav-label">工作区</div>
            {navigation}
            <div className="sidebar-spacer" />
            <div className="mobile-account">
              <div className="avatar">{user.email.slice(0, 1).toUpperCase()}</div>
              <div>
                <strong>{user.email}</strong>
                <span>{user.role === "admin" ? "管理员" : "用户"}</span>
              </div>
            </div>
            <button className="theme-button" type="button" onClick={onLogout}>
              <LogOut size={16} />
              <span>退出登录</span>
            </button>
          </aside>
        </div>
      ) : null}
    </div>
  );
}

function Brand({ compact }: { compact?: boolean }) {
  return (
    <div className={cx("brand", compact && "brand-compact")} aria-label="S2AM-GO">
      <span className="brand-mark"><span /></span>
      <span className="brand-name">S2AM<span>-GO</span></span>
    </div>
  );
}
