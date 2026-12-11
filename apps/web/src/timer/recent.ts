import type { TimeEntry } from "@timetrack/api-client";

export type TimerBody = { jiraIssueKey?: string; activityId?: string };

/** Alvo de um lançamento recente, para dar play com um clique. */
export type RecentTarget = { id: string; label: string; title: string; body: TimerBody };

/** Quantos dias para trás a barra procura os alvos recentes. */
export const RECENT_DAYS = 14;
const RECENT_MAX = 4;

/** Os últimos alvos distintos em que a pessoa lançou horas, do mais recente. */
export function recentTargets(entries: TimeEntry[], exclude?: TimerBody): RecentTarget[] {
  const seen = new Set<string>();
  const out: RecentTarget[] = [];
  const sorted = [...entries].sort((a, b) => Date.parse(b.startedAt) - Date.parse(a.startedAt));
  for (const e of sorted) {
    const t: RecentTarget | null = e.jiraIssue
      ? {
          id: `issue:${e.jiraIssue.key}`,
          label: e.jiraIssue.key,
          title: e.jiraIssue.summary,
          body: { jiraIssueKey: e.jiraIssue.key },
        }
      : e.activity
        ? { id: `activity:${e.activity.id}`, label: e.activity.name, title: "Atividade interna", body: { activityId: e.activity.id } }
        : null;
    if (!t || seen.has(t.id)) continue;
    seen.add(t.id);
    if (exclude && (t.body.jiraIssueKey ?? t.body.activityId) === (exclude.jiraIssueKey ?? exclude.activityId)) continue;
    out.push(t);
    if (out.length === RECENT_MAX) break;
  }
  return out;
}
