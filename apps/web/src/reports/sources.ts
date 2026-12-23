import type { SpreadsheetSource } from "@timetrack/api-client";

/** Origens das horas juntas por projeto do Jira; cada atividade é um grupo. */
export type SourceGroup = {
  kind: "project" | "activity";
  ref: string;
  label: string;
  minutes: number;
  sources: SpreadsheetSource[];
};

/** Minutos da origem nos meses escolhidos. */
export function minutesIn(source: SpreadsheetSource, months: string[]) {
  return source.minutes.reduce((n, m) => (months.includes(m.month) ? n + m.minutes : n), 0);
}

export function groupSources(sources: SpreadsheetSource[], months: string[]): SourceGroup[] {
  const groups = new Map<string, SourceGroup>();
  for (const source of sources) {
    const minutes = minutesIn(source, months);
    const { issue, activity } = source;
    if (minutes === 0 || (!issue && !activity)) continue;
    const kind = issue ? "project" : "activity";
    const ref = issue ? issue.projectKey : activity!.id;
    let group = groups.get(`${kind}:${ref}`);
    if (!group) {
      const label = issue ? `${issue.projectName} (${issue.projectKey})` : `${activity!.name} (atividade interna)`;
      group = { kind, ref, label, minutes: 0, sources: [] };
      groups.set(`${kind}:${ref}`, group);
    }
    group.minutes += minutes;
    group.sources.push(source);
  }
  return [...groups.values()];
}
