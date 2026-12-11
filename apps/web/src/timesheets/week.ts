import type { TimeEntry, TimesheetStatus } from "@timetrack/api-client";

/** Data local no formato AAAA-MM-DD. */
function isoDate(d: Date): string {
  const p = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`;
}

function parse(week: string): Date {
  const [y = 1970, m = 1, d = 1] = week.split("-").map(Number);
  return new Date(y, m - 1, d);
}

/** Segunda-feira da semana de `d` (a API conta a semana de segunda a domingo). */
export function mondayOf(d: Date): string {
  const day = new Date(d.getFullYear(), d.getMonth(), d.getDate());
  const offset = (day.getDay() + 6) % 7;
  day.setDate(day.getDate() - offset);
  return isoDate(day);
}

/** Soma semanas a uma segunda-feira AAAA-MM-DD. */
export function addWeeks(week: string, n: number): string {
  const d = parse(week);
  d.setDate(d.getDate() + 7 * n);
  return isoDate(d);
}

const dayMonth = new Intl.DateTimeFormat("pt-BR", { day: "2-digit", month: "2-digit" });

/** "30/11 a 06/12" */
export function weekLabel(week: string): string {
  const start = parse(week);
  const end = parse(addWeeks(week, 1));
  end.setDate(end.getDate() - 1);
  return `${dayMonth.format(start)} a ${dayMonth.format(end)}`;
}

/** 150 → "2h30" */
export function formatMinutes(min: number): string {
  const h = Math.floor(min / 60);
  const m = min % 60;
  return m === 0 ? `${h}h` : `${h}h${String(m).padStart(2, "0")}`;
}

export const STATUS_LABEL: Record<TimesheetStatus, string> = {
  draft: "Rascunho",
  submitted: "Aguardando aprovação",
  approved: "Aprovada",
  returned: "Devolvida",
};

/** Dia e horário de um bloco no fuso da semana. */
export function entryWhen(e: TimeEntry, timeZone: string): { day: string; time: string } {
  const day = new Intl.DateTimeFormat("pt-BR", { weekday: "short", day: "2-digit", month: "2-digit", timeZone });
  const hm = new Intl.DateTimeFormat("pt-BR", { hour: "2-digit", minute: "2-digit", timeZone });
  const start = new Date(e.startedAt);
  const end = e.endedAt ? hm.format(new Date(e.endedAt)) : "agora";
  return { day: day.format(start), time: `${hm.format(start)}–${end}` };
}

/** "PROJ-1 Título" ou o nome da atividade. */
export function entryTarget(e: TimeEntry): string {
  if (e.jiraIssue) return `${e.jiraIssue.key} ${e.jiraIssue.summary}`;
  return e.activity?.name ?? "";
}
