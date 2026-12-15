import type { Me } from "@timetrack/api-client";
import type { ComponentType } from "react";
import { UserMenu } from "../auth/UserMenu";
import { linkHandler } from "../navigation";
import { KeyboardIcon, Logo, MonitorIcon, MoonIcon, SunIcon, XIcon } from "./icons";
import { PAGES, type PageId } from "./pages";
import { THEME_LABEL, type Theme } from "./theme";

const THEME_ICON: Record<Theme, ComponentType<{ size?: number }>> = {
  system: MonitorIcon,
  light: SunIcon,
  dark: MoonIcon,
};

/**
 * Menu lateral: marca, páginas, tema, atalhos e a pessoa logada. No celular
 * vira uma gaveta que abre pelo botão do topo.
 */
export function Sidebar({
  me,
  page,
  theme,
  onCycleTheme,
  onShowShortcuts,
  open,
  onClose,
  fetchImpl,
}: {
  me: Me;
  page: PageId;
  theme: Theme;
  onCycleTheme: () => void;
  onShowShortcuts: () => void;
  open: boolean;
  onClose: () => void;
  fetchImpl?: typeof fetch;
}) {
  const ThemeIcon = THEME_ICON[theme];
  return (
    <>
      {open && <div className="sidebar-backdrop" onClick={onClose} aria-hidden="true" />}
      <aside className={open ? "sidebar sidebar-open" : "sidebar"} aria-label="Menu">
        <div className="sidebar-brand">
          <Logo />
          <div>
            <strong>Timetrack</strong>
            <span>Lançamento de horas</span>
          </div>
          <button type="button" className="icon-button sidebar-close" aria-label="Fechar menu" onClick={onClose}>
            <XIcon />
          </button>
        </div>

        <nav className="sidebar-nav" aria-label="Principal">
          {PAGES.filter((p) => !p.adminOnly || me.role === "admin").map((p) => {
            const Icon = p.icon;
            return (
              <a
                key={p.id}
                href={p.path}
                aria-current={page === p.id ? "page" : undefined}
                onClick={(e) => {
                  linkHandler(p.path)(e);
                  onClose();
                }}
              >
                <Icon />
                <span>{p.label}</span>
              </a>
            );
          })}
        </nav>

        <div className="sidebar-footer">
          <div className="sidebar-tools">
            <button type="button" className="sidebar-tool" onClick={onCycleTheme} title="Trocar o tema">
              <ThemeIcon />
              <span>{THEME_LABEL[theme]}</span>
            </button>
            <button type="button" className="sidebar-tool" onClick={onShowShortcuts} title="Atalhos de teclado (?)">
              <KeyboardIcon />
              <span>Atalhos</span>
            </button>
          </div>
          <UserMenu me={me} fetchImpl={fetchImpl} />
        </div>
      </aside>
    </>
  );
}
