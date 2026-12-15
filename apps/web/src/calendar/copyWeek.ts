import type { TimeEntry } from "@timetrack/api-client";
import type { NewTimeEntry } from "./entries";
import { entryEndMs, isRunning } from "./layout";
import { addDays, dayOf, minuteOfDay, zonedTime } from "./time";

/** Um bloco da semana anterior e como ele fica nesta semana. */
export type CopyCandidate = {
  source: TimeEntry;
  startMs: number;
  endMs: number;
  body: NewTimeEntry;
  /** Por que não dá para copiar; vazio quando dá. */
  skip?: string;
};

/**
 * Leva cada bloco fechado da semana anterior para o mesmo dia da semana e o
 * mesmo horário (no fuso da pessoa) nesta semana. Marca os que caem em cima
 * de um bloco que já existe, ou depois do início do timer rodando (a API
 * recusa os dois).
 */
export function copyCandidates(previous: TimeEntry[], current: TimeEntry[], timeZone: string, nowMs: number): CopyCandidate[] {
  const running = current.find(isRunning);
  const runningStart = running ? Date.parse(running.startedAt) : null;
  const busy = current.map((e) => [Date.parse(e.startedAt), entryEndMs(e, nowMs)] as const);

  return previous
    .filter((e) => !isRunning(e) && (e.jiraIssue || e.activity))
    .sort((a, b) => Date.parse(a.startedAt) - Date.parse(b.startedAt))
    .map((e) => {
      const s = Date.parse(e.startedAt);
      const duration = Date.parse(e.endedAt!) - s;
      // Mesmo horário de parede uma semana depois (vale também na troca de horário de verão).
      const startMs = zonedTime(addDays(dayOf(s, timeZone), 7), minuteOfDay(s, timeZone), timeZone);
      const endMs = startMs + duration;
      const body: NewTimeEntry = {
        startedAt: new Date(startMs).toISOString(),
        endedAt: new Date(endMs).toISOString(),
        description: e.description,
        ...(e.jiraIssue ? { jiraIssueKey: e.jiraIssue.key } : { activityId: e.activity!.id }),
      };
      let skip: string | undefined;
      if (busy.some(([bs, be]) => startMs < be && endMs > bs)) skip = "já tem lançamento nesse horário";
      else if (runningStart != null && endMs > runningStart) skip = "depois do início do timer rodando";
      return { source: e, startMs, endMs, body, skip };
    });
}
