import { useMutation, useQueryClient } from "@tanstack/react-query";
import type { ApiClient, TimeEntry } from "@timetrack/api-client";
import { useEffect, useId, useMemo, useState } from "react";
import { type CopyCandidate, copyCandidates } from "./copyWeek";
import { ENTRIES_KEY, EntryError, newIdempotencyKey, useEntries } from "./entries";
import { entrySubtitle, entryTitle } from "./layout";
import { type DayKey, addDays, dayOf, formatClock, formatDayMonth, formatMinutes, formatWeek, formatWeekday, zonedTime } from "./time";

/**
 * Copia os blocos da semana anterior para a semana aberta, no mesmo dia da
 * semana e horário. A pessoa vê a lista antes e desmarca o que não quer; os
 * horários já ocupados ficam de fora. Tudo vai num pedido só (é tudo ou nada).
 */
export function CopyWeekDialog({
  api,
  monday,
  timeZone,
  nowMs,
  current,
  onClose,
  onCopied,
}: {
  api: ApiClient;
  monday: DayKey;
  timeZone: string;
  nowMs: number;
  /** Blocos da semana aberta. */
  current: TimeEntry[];
  onClose: () => void;
  onCopied: (created: TimeEntry[]) => void;
}) {
  const titleId = useId();
  const queryClient = useQueryClient();
  const prevMonday = addDays(monday, -7);
  const previous = useEntries(api, zonedTime(prevMonday, 0, timeZone), zonedTime(monday, 0, timeZone));
  // Só os blocos que começam na semana anterior (a busca traz também os que só encostam nela).
  const candidates = useMemo(() => {
    const items = (previous.data ?? []).filter((e) => {
      const d = dayOf(Date.parse(e.startedAt), timeZone);
      return d >= prevMonday && d < monday;
    });
    return copyCandidates(items, current, timeZone, nowMs);
  }, [previous.data, current, timeZone, nowMs, prevMonday, monday]);

  const [unchecked, setUnchecked] = useState<Set<string>>(() => new Set());
  const [idempotencyKey] = useState(newIdempotencyKey);
  const chosen = candidates.filter((c) => !c.skip && !unchecked.has(c.source.id));
  const totalMin = chosen.reduce((sum, c) => sum + (c.endMs - c.startMs) / 60_000, 0);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);

  const copy = useMutation({
    mutationFn: async (items: CopyCandidate[]) => {
      const { data, error, response } = await api.POST("/time-entries/bulk", {
        params: { header: { "Idempotency-Key": idempotencyKey } },
        body: { items: items.map((c) => c.body) },
      });
      if (!data) {
        const e = error as { code?: string; message?: string; index?: number } | undefined;
        const which = e?.index != null && items[e.index] ? ` (${describe(items[e.index]!, timeZone)})` : "";
        const msg = e?.message ? e.message.charAt(0).toUpperCase() + e.message.slice(1) : `A API respondeu ${response.status}`;
        throw new EntryError(e?.code ?? "", `${msg}${which}.`, response.status);
      }
      return data.items;
    },
    onSuccess: (created) => {
      void queryClient.invalidateQueries({ queryKey: ENTRIES_KEY });
      onCopied(created);
      onClose();
    },
  });

  const toggle = (id: string) =>
    setUnchecked((s) => {
      const next = new Set(s);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });

  return (
    <div className="dialog-backdrop" onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
      <div className="dialog dialog-wide" role="dialog" aria-modal="true" aria-labelledby={titleId}>
        <h2 id={titleId}>Copiar a semana anterior</h2>
        <p className="muted">
          Os blocos de {formatWeek(prevMonday)} vão para {formatWeek(monday)}, no mesmo dia da semana e horário. Os
          horários já ocupados ficam de fora.
        </p>

        {previous.isPending && <p className="muted">Carregando a semana anterior…</p>}
        {previous.error && (
          <p className="form-error" role="alert">
            Não foi possível carregar a semana anterior: {previous.error.message}
          </p>
        )}
        {previous.data && candidates.length === 0 && (
          <p className="empty-state">Nada foi lançado na semana anterior.</p>
        )}

        {candidates.length > 0 && (
          <ul className="copy-list" aria-label="Blocos da semana anterior">
            {candidates.map((c) => {
              const id = c.source.id;
              return (
                <li key={id} className={c.skip ? "copy-item copy-skip" : "copy-item"}>
                  <label>
                    <input
                      type="checkbox"
                      checked={!c.skip && !unchecked.has(id)}
                      disabled={!!c.skip || copy.isPending}
                      onChange={() => toggle(id)}
                    />
                    <span className="copy-when">
                      {formatWeekday(dayOf(c.startMs, timeZone))} {formatDayMonth(dayOf(c.startMs, timeZone))}
                      <span className="muted">
                        {" "}
                        {formatClock(c.startMs, timeZone)}–{formatClock(c.endMs, timeZone)}
                      </span>
                    </span>
                    <span className="copy-target">
                      <strong>{entryTitle(c.source)}</strong> <span className="muted">{entrySubtitle(c.source)}</span>
                      {c.skip && <span className="copy-reason"> · {c.skip}</span>}
                    </span>
                    <span className="copy-duration">{formatMinutes((c.endMs - c.startMs) / 60_000)}</span>
                  </label>
                </li>
              );
            })}
          </ul>
        )}

        {copy.error && (
          <p className="form-error" role="alert">
            {copy.error.message}
          </p>
        )}

        <div className="dialog-actions">
          <span className="muted">
            {chosen.length > 0 && `${chosen.length} ${chosen.length === 1 ? "bloco" : "blocos"} · ${formatMinutes(totalMin)}`}
          </span>
          <span className="spacer" />
          <button type="button" className="button" onClick={onClose}>
            Cancelar
          </button>
          <button
            type="button"
            className="button button-primary"
            disabled={chosen.length === 0 || copy.isPending}
            onClick={() => copy.mutate(chosen)}
          >
            {copy.isPending ? "Copiando…" : `Copiar ${chosen.length === 1 ? "1 bloco" : `${chosen.length} blocos`}`}
          </button>
        </div>
      </div>
    </div>
  );
}

function describe(c: CopyCandidate, timeZone: string) {
  return `${entryTitle(c.source)} em ${formatDayMonth(dayOf(c.startMs, timeZone))} às ${formatClock(c.startMs, timeZone)}`;
}
