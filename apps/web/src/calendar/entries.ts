import { keepPreviousData, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import type { ApiClient, TimeEntry, components } from "@timetrack/api-client";

export type NewTimeEntry = components["schemas"]["NewTimeEntry"];
export type TimeEntryPatch = components["schemas"]["TimeEntryPatch"];

export const ENTRIES_KEY = ["time-entries"] as const;

/** Mensagens para os códigos de erro da API de lançamentos. */
const ERRORS: Record<string, string> = {
  overlap: "Já existe um lançamento nesse horário.",
  locked: "Este lançamento já foi enviado ou aprovado e não pode mudar.",
  timer_running: "O fim do bloco do timer rodando só muda pelo timer (pause ou pare).",
  version_mismatch: "Este bloco mudou em outra aba. O calendário foi atualizado; tente de novo.",
  jira_issue_unknown: "Essa issue não foi encontrada. Escolha a issue pelo seletor.",
  activity_unknown: "Essa atividade não existe mais.",
  activity_inactive: "Essa atividade foi desativada.",
  not_found: "Este lançamento não existe mais.",
};

export class EntryError extends Error {
  constructor(
    readonly code: string,
    message: string,
    readonly status: number,
  ) {
    super(message);
  }
}

function fail(error: unknown, response: Response): never {
  const body = error as { code?: string; message?: string } | undefined;
  const code = body?.code ?? "";
  let message = ERRORS[code] ?? body?.message ?? `A API respondeu ${response.status}.`;
  if (!ERRORS[code] && body?.message) message = body.message.charAt(0).toUpperCase() + body.message.slice(1) + ".";
  throw new EntryError(code, message, response.status);
}

/** Lançamentos que tocam `[fromMs, toMs)`. */
export function useEntries(api: ApiClient, fromMs: number, toMs: number) {
  const from = new Date(fromMs).toISOString();
  const to = new Date(toMs).toISOString();
  return useQuery({
    queryKey: [...ENTRIES_KEY, from, to],
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET("/time-entries", { params: { query: { from, to } }, signal });
      if (!data) fail(error, response);
      return data.items;
    },
    placeholderData: keepPreviousData,
  });
}

/** Chave de idempotência por tentativa (ao abrir o formulário ou soltar o bloco). */
export function newIdempotencyKey() {
  if (typeof crypto !== "undefined" && "randomUUID" in crypto) return crypto.randomUUID();
  return `${Date.now()}-${Math.random().toString(36).slice(2)}`;
}

export type CreateArgs = { body: NewTimeEntry; idempotencyKey: string };
export type UpdateArgs = { entry: TimeEntry; patch: TimeEntryPatch; optimistic?: Partial<TimeEntry> };

/**
 * Criar, alterar e excluir blocos. Alterar e excluir atualizam o calendário
 * na hora (otimista) e desfazem se a API recusar.
 */
export function useEntryMutations(api: ApiClient) {
  const queryClient = useQueryClient();

  async function optimistic(change: (items: TimeEntry[]) => TimeEntry[]) {
    await queryClient.cancelQueries({ queryKey: ENTRIES_KEY });
    const snapshot = queryClient.getQueriesData<TimeEntry[]>({ queryKey: ENTRIES_KEY });
    for (const [key, items] of snapshot) {
      if (items) queryClient.setQueryData(key, change(items));
    }
    return { snapshot };
  }

  function rollback(ctx: { snapshot: [readonly unknown[], TimeEntry[] | undefined][] } | undefined) {
    for (const [key, items] of ctx?.snapshot ?? []) queryClient.setQueryData(key, items);
  }

  const invalidate = () => queryClient.invalidateQueries({ queryKey: ENTRIES_KEY });

  const create = useMutation({
    mutationFn: async ({ body, idempotencyKey }: CreateArgs) => {
      const { data, error, response } = await api.POST("/time-entries", {
        params: { header: { "Idempotency-Key": idempotencyKey } },
        body,
      });
      if (!data) fail(error, response);
      return data;
    },
    onSettled: invalidate,
  });

  const update = useMutation({
    mutationFn: async ({ entry, patch }: UpdateArgs) => {
      const { data, error, response } = await api.PATCH("/time-entries/{id}", {
        params: { path: { id: entry.id }, header: { "If-Match": `"${entry.version}"` } },
        body: patch,
      });
      if (!data) fail(error, response);
      return data;
    },
    onMutate: ({ entry, patch, optimistic: extra }) =>
      optimistic((items) =>
        items.map((e) =>
          e.id === entry.id
            ? {
                ...e,
                ...(patch.startedAt ? { startedAt: patch.startedAt } : {}),
                ...(patch.endedAt ? { endedAt: patch.endedAt } : {}),
                ...(patch.description !== undefined ? { description: patch.description } : {}),
                ...extra,
              }
            : e,
        ),
      ),
    onError: (_err, _vars, ctx) => rollback(ctx),
    onSettled: invalidate,
  });

  const remove = useMutation({
    mutationFn: async (entry: TimeEntry) => {
      const { error, response } = await api.DELETE("/time-entries/{id}", {
        params: { path: { id: entry.id }, header: { "If-Match": `"${entry.version}"` } },
      });
      if (!response.ok) fail(error, response);
    },
    onMutate: (entry) => optimistic((items) => items.filter((e) => e.id !== entry.id)),
    onError: (_err, _vars, ctx) => rollback(ctx),
    onSettled: invalidate,
  });

  return { create, update, remove };
}
