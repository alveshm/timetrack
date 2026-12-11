import { useCallback, useSyncExternalStore } from "react";

/**
 * Meta de horas da pessoa: quanto quer lançar por dia útil e quais dias da
 * semana contam. Fica no navegador (localStorage), por pessoa.
 */
export type Goals = {
  /** Minutos por dia útil. */
  dailyMin: number;
  /** Dias úteis, 1 = segunda ... 7 = domingo. */
  workDays: number[];
};

export const DEFAULT_GOALS: Goals = { dailyMin: 8 * 60, workDays: [1, 2, 3, 4, 5] };

const EVENT = "timetrack:goals";
const keyOf = (userId: string) => `timetrack:goals:${userId}`;

function parse(raw: string | null): Goals {
  if (!raw) return DEFAULT_GOALS;
  try {
    const v = JSON.parse(raw) as Partial<Goals>;
    const dailyMin = Number(v.dailyMin);
    const workDays = Array.isArray(v.workDays)
      ? [...new Set(v.workDays.map(Number).filter((d) => d >= 1 && d <= 7))].sort((a, b) => a - b)
      : DEFAULT_GOALS.workDays;
    return {
      dailyMin: Number.isFinite(dailyMin) && dailyMin >= 0 && dailyMin <= 24 * 60 ? Math.round(dailyMin) : DEFAULT_GOALS.dailyMin,
      workDays,
    };
  } catch {
    return DEFAULT_GOALS;
  }
}

// O useSyncExternalStore compara por referência: guarda o último valor lido por chave.
const cache = new Map<string, { raw: string | null; goals: Goals }>();

function read(userId: string): Goals {
  let raw: string | null = null;
  try {
    raw = window.localStorage.getItem(keyOf(userId));
  } catch {
    // Sem localStorage: fica a meta padrão.
  }
  const hit = cache.get(userId);
  if (hit && hit.raw === raw) return hit.goals;
  const goals = parse(raw);
  cache.set(userId, { raw, goals });
  return goals;
}

function subscribe(onChange: () => void) {
  window.addEventListener("storage", onChange);
  window.addEventListener(EVENT, onChange);
  return () => {
    window.removeEventListener("storage", onChange);
    window.removeEventListener(EVENT, onChange);
  };
}

/** Meta da pessoa e a função que grava outra (vale para todas as abas). */
export function useGoals(userId: string): [Goals, (g: Goals) => void] {
  const goals = useSyncExternalStore(subscribe, () => read(userId), () => DEFAULT_GOALS);
  const save = useCallback(
    (g: Goals) => {
      try {
        window.localStorage.setItem(keyOf(userId), JSON.stringify(g));
      } catch {
        // Sem localStorage: não tem onde guardar.
      }
      window.dispatchEvent(new Event(EVENT));
    },
    [userId],
  );
  return [goals, save];
}

/** Dia da semana ISO (1 = segunda ... 7 = domingo) de um dia AAAA-MM-DD. */
export function isoWeekday(day: string): number {
  const [y = 1970, m = 1, d = 1] = day.split("-").map(Number);
  const wd = new Date(Date.UTC(y, m - 1, d)).getUTCDay();
  return wd === 0 ? 7 : wd;
}

/** Meta do dia (0 fora dos dias úteis). */
export function dayGoal(goals: Goals, day: string): number {
  return goals.workDays.includes(isoWeekday(day)) ? goals.dailyMin : 0;
}

/** Meta da semana: a do dia vezes os dias úteis. */
export function weekGoal(goals: Goals): number {
  return goals.dailyMin * goals.workDays.length;
}

export const WEEKDAY_SHORT = ["Seg", "Ter", "Qua", "Qui", "Sex", "Sáb", "Dom"];
