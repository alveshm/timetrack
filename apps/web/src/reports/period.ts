/** Datas no formato do `<input type="date">` (AAAA-MM-DD), no fuso do navegador. */
export type Period = { from: string; until: string };

function pad(n: number) {
  return String(n).padStart(2, "0");
}

export function toDateInput(d: Date) {
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
}

function parseDateInput(s: string) {
  const [y = 0, m = 1, d = 1] = s.split("-").map(Number);
  return new Date(y, m - 1, d);
}

function addDays(d: Date, days: number) {
  return new Date(d.getFullYear(), d.getMonth(), d.getDate() + days);
}

/** Segunda-feira da semana de `d`. */
function monday(d: Date) {
  return addDays(d, -((d.getDay() + 6) % 7));
}

export const PRESETS = {
  thisWeek: "Esta semana",
  lastWeek: "Semana passada",
  thisMonth: "Este mês",
  lastMonth: "Mês passado",
} as const;

export type Preset = keyof typeof PRESETS;

export function presetPeriod(preset: Preset, today = new Date()): Period {
  const t = new Date(today.getFullYear(), today.getMonth(), today.getDate());
  switch (preset) {
    case "thisWeek": {
      const start = monday(t);
      return { from: toDateInput(start), until: toDateInput(addDays(start, 6)) };
    }
    case "lastWeek": {
      const start = addDays(monday(t), -7);
      return { from: toDateInput(start), until: toDateInput(addDays(start, 6)) };
    }
    case "thisMonth":
      return {
        from: toDateInput(new Date(t.getFullYear(), t.getMonth(), 1)),
        until: toDateInput(new Date(t.getFullYear(), t.getMonth() + 1, 0)),
      };
    case "lastMonth":
      return {
        from: toDateInput(new Date(t.getFullYear(), t.getMonth() - 1, 1)),
        until: toDateInput(new Date(t.getFullYear(), t.getMonth(), 0)),
      };
  }
}

/**
 * Intervalo da API: `[meia-noite de from, meia-noite do dia seguinte a until)`
 * no fuso do navegador, em ISO (UTC). Devolve null se as datas não fecham.
 */
export function toRange(p: Period): { from: string; to: string } | null {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(p.from) || !/^\d{4}-\d{2}-\d{2}$/.test(p.until)) return null;
  const from = parseDateInput(p.from);
  const to = addDays(parseDateInput(p.until), 1);
  if (to <= from) return null;
  return { from: from.toISOString(), to: to.toISOString() };
}

/** 90 -> "1h30", 45 -> "0h45". */
export function formatMinutes(min: number) {
  return `${Math.floor(min / 60)}h${pad(min % 60)}`;
}
