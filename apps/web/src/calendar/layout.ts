import type { TimeEntry } from "@timetrack/api-client";
import { type DayKey, addDays, dayOf, formatClock, minuteOfDay, zonedTime } from "./time";

/** Grade de 15 minutos. */
export const SLOT_MIN = 15;
export const HOUR_PX = 48;
export const PX_PER_MIN = HOUR_PX / 60;
export const DAY_MIN = 24 * 60;
/** Hora em que a grade abre rolada. */
export const FIRST_VISIBLE_HOUR = 7;

/** Pedaço de um bloco dentro de um dia (um bloco que passa da meia-noite vira dois). */
export type Segment = {
  entry: TimeEntry;
  day: DayKey;
  startMin: number;
  endMin: number;
  /** O bloco começou num dia anterior. */
  clippedStart: boolean;
  /** O bloco termina num dia seguinte. */
  clippedEnd: boolean;
};

/** Fim do bloco; um timer rodando vai até agora. */
export function entryEndMs(entry: TimeEntry, nowMs: number) {
  return entry.endedAt ? Date.parse(entry.endedAt) : Math.max(nowMs, Date.parse(entry.startedAt));
}

export function segmentsForDay(entries: TimeEntry[], day: DayKey, timeZone: string, nowMs: number): Segment[] {
  const dayStart = zonedTime(day, 0, timeZone);
  const dayEnd = zonedTime(addDays(day, 1), 0, timeZone);
  const dayLen = (dayEnd - dayStart) / 60_000;
  const out: Segment[] = [];
  for (const entry of entries) {
    const s = Date.parse(entry.startedAt);
    const e = entryEndMs(entry, nowMs);
    if (e <= dayStart || s >= dayEnd) continue;
    // Num dia de 23 ou 25 horas a grade continua com 24: ajusta na proporção.
    const scale = DAY_MIN / dayLen;
    out.push({
      entry,
      day,
      startMin: Math.max(0, ((s - dayStart) / 60_000) * scale),
      endMin: Math.min(DAY_MIN, ((e - dayStart) / 60_000) * scale),
      clippedStart: s < dayStart,
      clippedEnd: e > dayEnd,
    });
  }
  return out.sort((a, b) => a.startMin - b.startMin);
}

/** Minutos lançados no dia (o timer rodando conta até agora). */
export function minutesOnDay(entries: TimeEntry[], day: DayKey, timeZone: string, nowMs: number) {
  const dayStart = zonedTime(day, 0, timeZone);
  const dayEnd = zonedTime(addDays(day, 1), 0, timeZone);
  let total = 0;
  for (const entry of entries) {
    const s = Math.max(Date.parse(entry.startedAt), dayStart);
    const e = Math.min(entryEndMs(entry, nowMs), dayEnd);
    if (e > s) total += (e - s) / 60_000;
  }
  return total;
}

export function snap(min: number, step = SLOT_MIN) {
  return Math.round(min / step) * step;
}

export function clamp(n: number, lo: number, hi: number) {
  return Math.min(hi, Math.max(lo, n));
}

/** Matiz estável por projeto do Jira (atividades internas ficam cinza). */
export function projectHue(projectKey: string) {
  let h = 0;
  for (let i = 0; i < projectKey.length; i++) h = (h * 31 + projectKey.charCodeAt(i)) >>> 0;
  // Ângulo de ouro: chaves parecidas caem em cores bem diferentes.
  return Math.round((h * 137.508) % 360);
}

/** Só rascunho pode mudar: enviado e aprovado ficam travados. */
export function isLocked(entry: TimeEntry) {
  return entry.status !== "draft";
}

export function isRunning(entry: TimeEntry) {
  return entry.endedAt == null;
}

/** "PROJ-1" ou o nome da atividade. */
export function entryTitle(entry: TimeEntry) {
  return entry.jiraIssue?.key ?? entry.activity?.name ?? "Sem issue";
}

export function entrySubtitle(entry: TimeEntry) {
  return entry.jiraIssue?.summary ?? (entry.activity ? "Atividade interna" : "");
}

/** Bloco novo: o intervalo que a pessoa desenhou (ou o padrão do botão). */
export type NewBlock = { startMs: number; endMs: number };

/** Bloco sugerido pelo botão "+ Lançamento" e pelo "Adicionar" da lista. */
export function defaultBlock(day: DayKey, timeZone: string, nowMs: number): NewBlock {
  const today = dayOf(nowMs, timeZone);
  // Hoje: a hora cheia atual; outro dia: 9h.
  const startMin = day === today ? Math.floor(minuteOfDay(nowMs, timeZone) / 60) * 60 : 9 * 60;
  const startMs = zonedTime(day, Math.min(startMin, 23 * 60), timeZone);
  return { startMs, endMs: startMs + 3_600_000 };
}

/**
 * Explica a sobreposição recusada pela API: com o timer rodando, nada pode
 * ser lançado depois do início dele, mesmo que a grade pareça vazia.
 */
export function overlapHint(entries: TimeEntry[], endMs: number, timeZone: string): string | null {
  const running = entries.find(isRunning);
  if (!running) return null;
  const start = Date.parse(running.startedAt);
  if (endMs <= start) return null;
  return `O timer está rodando desde ${formatClock(start, timeZone)} e nada pode ser lançado depois disso. Pause ou pare o timer antes.`;
}
