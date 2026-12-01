/**
 * Datas do calendário no fuso do perfil da pessoa (`Me.timezone`), e não no
 * fuso do navegador. Um dia é uma string AAAA-MM-DD (data de parede no fuso);
 * um instante é um número em milissegundos (UTC).
 */
export type DayKey = string;

const MINUTE = 60_000;

const partsCache = new Map<string, Intl.DateTimeFormat>();

function partsFormat(timeZone: string) {
  let f = partsCache.get(timeZone);
  if (!f) {
    f = new Intl.DateTimeFormat("en-US", {
      timeZone,
      hourCycle: "h23",
      year: "numeric",
      month: "2-digit",
      day: "2-digit",
      hour: "2-digit",
      minute: "2-digit",
      second: "2-digit",
    });
    partsCache.set(timeZone, f);
  }
  return f;
}

type WallTime = { year: number; month: number; day: number; hour: number; minute: number; second: number };

/** Data e hora de parede de um instante no fuso. */
export function wallTime(ms: number, timeZone: string): WallTime {
  const out: Record<string, number> = {};
  for (const p of partsFormat(timeZone).formatToParts(new Date(ms))) {
    if (p.type !== "literal") out[p.type] = Number(p.value);
  }
  return {
    year: out.year ?? 1970,
    month: out.month ?? 1,
    day: out.day ?? 1,
    // Alguns motores escrevem meia-noite como 24 mesmo com h23.
    hour: (out.hour ?? 0) % 24,
    minute: out.minute ?? 0,
    second: out.second ?? 0,
  };
}

/** Quanto o fuso está à frente do UTC no instante (em ms). */
function offsetAt(ms: number, timeZone: string) {
  const w = wallTime(ms, timeZone);
  const asUTC = Date.UTC(w.year, w.month - 1, w.day, w.hour, w.minute, w.second);
  return asUTC - Math.floor(ms / 1000) * 1000;
}

function pad(n: number) {
  return String(n).padStart(2, "0");
}

function parseDay(day: DayKey) {
  const [y = 1970, m = 1, d = 1] = day.split("-").map(Number);
  return { y, m, d };
}

/** Instante de `minutes` minutos depois da meia-noite de parede de `day` no fuso. */
export function zonedTime(day: DayKey, minutes: number, timeZone: string): number {
  const { y, m, d } = parseDay(day);
  const wall = Date.UTC(y, m - 1, d, 0, minutes);
  let ms = wall - offsetAt(wall, timeZone);
  // Perto de mudança de horário de verão o deslocamento muda: confere uma vez.
  const again = wall - offsetAt(ms, timeZone);
  if (again !== ms) ms = again;
  return ms;
}

/** Dia (AAAA-MM-DD) de um instante no fuso. */
export function dayOf(ms: number, timeZone: string): DayKey {
  const w = wallTime(ms, timeZone);
  return `${w.year}-${pad(w.month)}-${pad(w.day)}`;
}

/** Minutos desde a meia-noite de parede (0 a 1439). */
export function minuteOfDay(ms: number, timeZone: string) {
  const w = wallTime(ms, timeZone);
  return w.hour * 60 + w.minute;
}

export function addDays(day: DayKey, n: number): DayKey {
  const { y, m, d } = parseDay(day);
  const dt = new Date(Date.UTC(y, m - 1, d + n));
  return `${dt.getUTCFullYear()}-${pad(dt.getUTCMonth() + 1)}-${pad(dt.getUTCDate())}`;
}

/** Segunda-feira da semana do dia (a semana vai de segunda a domingo). */
export function mondayOf(day: DayKey): DayKey {
  const { y, m, d } = parseDay(day);
  const weekday = new Date(Date.UTC(y, m - 1, d)).getUTCDay();
  return addDays(day, -((weekday + 6) % 7));
}

export function weekDays(monday: DayKey): DayKey[] {
  return Array.from({ length: 7 }, (_, i) => addDays(monday, i));
}

export function isDayKey(s: string | null | undefined): s is DayKey {
  return !!s && /^\d{4}-\d{2}-\d{2}$/.test(s) && !Number.isNaN(Date.parse(`${s}T00:00:00Z`));
}

const weekdayShort = new Intl.DateTimeFormat("pt-BR", { weekday: "short", timeZone: "UTC" });
const dayMonth = new Intl.DateTimeFormat("pt-BR", { day: "2-digit", month: "2-digit", timeZone: "UTC" });
const longDay = new Intl.DateTimeFormat("pt-BR", {
  weekday: "long",
  day: "numeric",
  month: "long",
  timeZone: "UTC",
});

function dayDate(day: DayKey) {
  const { y, m, d } = parseDay(day);
  return new Date(Date.UTC(y, m - 1, d));
}

/** "seg." */
export function formatWeekday(day: DayKey) {
  return weekdayShort.format(dayDate(day));
}

/** "30/11" */
export function formatDayMonth(day: DayKey) {
  return dayMonth.format(dayDate(day));
}

/** "segunda-feira, 30 de novembro" */
export function formatLongDay(day: DayKey) {
  return longDay.format(dayDate(day));
}

/** "30/11 a 06/12" */
export function formatWeek(monday: DayKey) {
  return `${formatDayMonth(monday)} a ${formatDayMonth(addDays(monday, 6))}`;
}

/** "09:30" no fuso. */
export function formatClock(ms: number, timeZone: string) {
  const w = wallTime(ms, timeZone);
  return `${pad(w.hour)}:${pad(w.minute)}`;
}

/** "09:30" a partir de minutos do dia (1440 vira "24:00"). */
export function formatMinuteOfDay(min: number) {
  return `${pad(Math.floor(min / 60))}:${pad(Math.round(min % 60))}`;
}

/** "09:30" -> 570; null se não for um horário. Aceita "24:00". */
export function parseClock(s: string): number | null {
  const m = /^(\d{1,2}):(\d{2})$/.exec(s.trim());
  if (!m) return null;
  const h = Number(m[1]);
  const min = Number(m[2]);
  if (min > 59 || h > 24 || (h === 24 && min > 0)) return null;
  return h * 60 + min;
}

/** 150 -> "2h30", 120 -> "2h", 0 -> "0h". */
export function formatMinutes(total: number) {
  const min = Math.max(0, Math.round(total));
  const h = Math.floor(min / 60);
  const m = min % 60;
  return m === 0 ? `${h}h` : `${h}h${pad(m)}`;
}

export function minutesBetween(fromMs: number, toMs: number) {
  return (toMs - fromMs) / MINUTE;
}
