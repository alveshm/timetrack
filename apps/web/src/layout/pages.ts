import type { ComponentType } from "react";
import { CalendarIcon, ChartIcon, CheckCircleIcon, PlugIcon, SettingsIcon } from "./icons";

export type PageId = "calendar" | "reports" | "approval" | "connections" | "admin";

type PageDef = { id: PageId; path: string; label: string; icon: ComponentType<{ size?: number }>; adminOnly?: boolean };

export const PAGES: PageDef[] = [
  { id: "calendar", path: "/", label: "Calendário", icon: CalendarIcon },
  { id: "reports", path: "/relatorios", label: "Relatórios", icon: ChartIcon },
  { id: "approval", path: "/aprovacao", label: "Aprovação semanal", icon: CheckCircleIcon },
  { id: "connections", path: "/conexoes", label: "Conexões", icon: PlugIcon },
  { id: "admin", path: "/admin", label: "Administração", icon: SettingsIcon, adminOnly: true },
];

/** Página do caminho da URL; caminhos desconhecidos caem no calendário. */
export function pageOf(path: string): PageId {
  const found = PAGES.find((p) => p.path !== "/" && (path === p.path || path.startsWith(`${p.path}/`)));
  return found?.id ?? "calendar";
}
