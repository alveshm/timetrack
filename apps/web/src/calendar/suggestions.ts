import { keepPreviousData, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import type { ApiClient, CalendarSuggestion, TimeEntry } from "@timetrack/api-client";
import { DAY_MIN, entryEndMs } from "./layout";
import { type DayKey, addDays, zonedTime } from "./time";

export const SUGGESTIONS_KEY = ["calendar-suggestions"] as const;

/**
 * De quanto em quanto tempo o calendário busca sugestões novas. O worker lê
 * a agenda segundos depois do aviso do Outlook; com isso a reunião nova
 * aparece em até um minuto e pouco.
 */
export const SUGGESTIONS_REFRESH_MS = 60_000;

/** Reuniões do Outlook que tocam `[fromMs, toMs)` e ainda não viraram lançamento. */
export function useSuggestions(api: ApiClient, fromMs: number, toMs: number) {
  const from = new Date(fromMs).toISOString();
  const to = new Date(toMs).toISOString();
  return useQuery({
    queryKey: [...SUGGESTIONS_KEY, from, to],
    queryFn: async ({ signal }) => {
      const { data } = await api.GET("/calendar-suggestions", { params: { query: { from, to } }, signal });
      // Sem sugestões (ou com a API sem a rota) o calendário segue normal.
      return data?.items ?? [];
    },
    placeholderData: keepPreviousData,
    refetchInterval: SUGGESTIONS_REFRESH_MS,
  });
}

/** Aceitar (depois de criar o lançamento) e ignorar. As duas tiram a sugestão da tela na hora. */
export function useSuggestionMutations(api: ApiClient) {
  const queryClient = useQueryClient();
  const hide = (id: string) => {
    for (const [key, items] of queryClient.getQueriesData<CalendarSuggestion[]>({ queryKey: SUGGESTIONS_KEY })) {
      if (items) queryClient.setQueryData(key, items.filter((s) => s.id !== id));
    }
  };
  const invalidate = () => queryClient.invalidateQueries({ queryKey: SUGGESTIONS_KEY });

  const accept = useMutation({
    mutationFn: async ({ id, timeEntryId }: { id: string; timeEntryId: string }) => {
      const { data, response } = await api.POST("/calendar-suggestions/{suggestionId}/accept", {
        params: { path: { suggestionId: id } },
        body: { timeEntryId },
      });
      if (!data) throw new Error(`A API respondeu ${response.status}.`);
      return data;
    },
    onMutate: ({ id }) => hide(id),
    onSettled: invalidate,
  });

  const dismiss = useMutation({
    mutationFn: async (id: string) => {
      const { data, response } = await api.POST("/calendar-suggestions/{suggestionId}/dismiss", {
        params: { path: { suggestionId: id } },
      });
      if (!data) throw new Error(`A API respondeu ${response.status}.`);
      return data;
    },
    onMutate: (id) => hide(id),
    onSettled: invalidate,
  });

  return { accept, dismiss };
}

/**
 * Sugestões que valem mostrar: some a reunião que já tem lançamento cobrindo
 * pelo menos metade dela (a pessoa lançou à mão).
 */
export function visibleSuggestions(suggestions: CalendarSuggestion[], entries: TimeEntry[], nowMs: number) {
  return suggestions.filter((s) => {
    const start = Date.parse(s.startsAt);
    const end = Date.parse(s.endsAt);
    let covered = 0;
    for (const e of entries) {
      const from = Math.max(start, Date.parse(e.startedAt));
      const to = Math.min(end, entryEndMs(e, nowMs));
      if (to > from) covered += to - from;
    }
    return covered * 2 < end - start;
  });
}

export type SuggestionSegment = { suggestion: CalendarSuggestion; startMin: number; endMin: number };

/** Pedaços das sugestões dentro do dia (como os blocos, em minutos da grade). */
export function suggestionSegments(suggestions: CalendarSuggestion[], day: DayKey, timeZone: string) {
  const dayStart = zonedTime(day, 0, timeZone);
  const dayEnd = zonedTime(addDays(day, 1), 0, timeZone);
  const scale = DAY_MIN / ((dayEnd - dayStart) / 60_000);
  const out: SuggestionSegment[] = [];
  for (const suggestion of suggestions) {
    const s = Date.parse(suggestion.startsAt);
    const e = Date.parse(suggestion.endsAt);
    if (e <= dayStart || s >= dayEnd) continue;
    out.push({
      suggestion,
      startMin: Math.max(0, ((s - dayStart) / 60_000) * scale),
      endMin: Math.min(DAY_MIN, ((e - dayStart) / 60_000) * scale),
    });
  }
  return out.sort((a, b) => a.startMin - b.startMin);
}

export function suggestionTitle(s: CalendarSuggestion) {
  return s.subject || "Reunião sem assunto";
}
