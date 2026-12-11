import type { TimeEntry } from "@timetrack/api-client";
import { entryEndMs, projectHue } from "./layout";

/** Minutos de cada bloco dentro da semana (o timer rodando conta até agora). */
function minutesIn(entry: TimeEntry, fromMs: number, toMs: number, nowMs: number) {
  const s = Math.max(Date.parse(entry.startedAt), fromMs);
  const e = Math.min(entryEndMs(entry, nowMs), toMs);
  return e > s ? (e - s) / 60_000 : 0;
}

type Bucket = { id: string; label: string; title: string; minutes: number; hue: number | null };

/** Soma os minutos por projeto e por issue (ou atividade), do maior para o menor. */
export function breakdown(entries: TimeEntry[], fromMs: number, toMs: number, nowMs: number) {
  const projects = new Map<string, Bucket>();
  const issues = new Map<string, Bucket>();
  for (const e of entries) {
    const min = minutesIn(e, fromMs, toMs, nowMs);
    if (min <= 0) continue;
    const p: Omit<Bucket, "minutes"> = e.jiraIssue
      ? { id: `p:${e.jiraIssue.projectKey}`, label: e.jiraIssue.projectKey, title: "", hue: projectHue(e.jiraIssue.projectKey) }
      : { id: "p:activities", label: "Atividades internas", title: "", hue: null };
    const i: Omit<Bucket, "minutes"> = e.jiraIssue
      ? { id: `i:${e.jiraIssue.key}`, label: e.jiraIssue.key, title: e.jiraIssue.summary, hue: projectHue(e.jiraIssue.projectKey) }
      : { id: `a:${e.activity?.id ?? "?"}`, label: e.activity?.name ?? "Atividade", title: "Atividade interna", hue: null };
    for (const [map, b] of [
      [projects, p],
      [issues, i],
    ] as const) {
      const cur = map.get(b.id);
      map.set(b.id, { ...b, minutes: (cur?.minutes ?? 0) + min });
    }
  }
  const sort = (m: Map<string, Bucket>) => [...m.values()].sort((a, b) => b.minutes - a.minutes);
  return { projects: sort(projects), issues: sort(issues) };
}
