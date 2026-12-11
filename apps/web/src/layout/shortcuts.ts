/** Atalhos de teclado do sistema, na ordem em que aparecem na ajuda. */
export const SHORTCUTS: { keys: string[]; label: string; where: string }[] = [
  { keys: ["N"], label: "Novo lançamento", where: "Calendário" },
  { keys: ["←", "→"], label: "Semana (ou dia) anterior e seguinte", where: "Calendário" },
  { keys: ["T"], label: "Voltar para hoje", where: "Calendário" },
  { keys: ["S"], label: "Ver a semana", where: "Calendário" },
  { keys: ["D"], label: "Ver o dia", where: "Calendário" },
  { keys: ["L"], label: "Ver a lista", where: "Calendário" },
  { keys: ["P"], label: "Pausar ou continuar o timer", where: "Qualquer página" },
  { keys: ["?"], label: "Mostrar esta ajuda", where: "Qualquer página" },
  { keys: ["Esc"], label: "Fechar janelas e menus", where: "Qualquer página" },
];

/** Um atalho só vale fora de campos de texto e sem Ctrl, Alt ou Cmd. */
export function isPlainKey(e: KeyboardEvent) {
  if (e.altKey || e.ctrlKey || e.metaKey || e.defaultPrevented) return false;
  const t = e.target as HTMLElement | null;
  if (t && (t.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName))) return false;
  // Com uma janela aberta, os atalhos da página ficam parados.
  return !document.querySelector("[aria-modal='true']");
}
