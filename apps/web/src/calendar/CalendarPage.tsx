import { useQueryClient } from "@tanstack/react-query";
import type { ApiClient, CalendarSuggestion, Me, TimeEntry } from "@timetrack/api-client";
import { useCallback, useEffect, useState } from "react";
import { TIMER_QUERY_KEY } from "../timer/timerState";
import { EntryDialog } from "./EntryDialog";
import { ENTRIES_KEY, EntryError, useEntries, useEntryMutations } from "./entries";
import { type NewBlock, defaultBlock, isRunning, minutesOnDay, overlapHint } from "./layout";
import { suggestionTitle, useSuggestionMutations, useSuggestions, visibleSuggestions } from "./suggestions";
import { type Change, WeekGrid } from "./WeekGrid";
import { WeekList } from "./WeekList";
import {
  type DayKey,
  addDays,
  dayOf,
  formatLongDay,
  formatClock,
  formatMinutes,
  formatWeek,
  isDayKey,
  mondayOf,
  weekDays,
  zonedTime,
} from "./time";

export type CalendarView = "semana" | "dia" | "lista";
const VIEWS: Record<CalendarView, string> = { semana: "Semana", dia: "Dia", lista: "Lista" };

const CONNECT_PATH = "/api/v1/integrations/jira/connect";

/** Dia e visão vêm da URL (`?dia=2026-12-01&visao=semana`), para recarregar no mesmo lugar. */
function readUrl(today: DayKey): { day: DayKey; view: CalendarView } {
  const params = new URLSearchParams(window.location.search);
  const day = params.get("dia");
  const view = params.get("visao");
  return {
    day: isDayKey(day) ? day : today,
    view: view === "dia" || view === "lista" ? view : "semana",
  };
}

function writeUrl(day: DayKey, view: CalendarView, today: DayKey) {
  const url = new URL(window.location.href);
  if (day === today) url.searchParams.delete("dia");
  else url.searchParams.set("dia", day);
  if (view === "semana") url.searchParams.delete("visao");
  else url.searchParams.set("visao", view);
  if (url.href !== window.location.href) window.history.replaceState(null, "", url);
}

/** Relógio da tela: anda a cada 30 s (o bloco do timer cresce junto). */
function useNow(intervalMs = 30_000) {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const id = window.setInterval(() => setNow(Date.now()), intervalMs);
    return () => window.clearInterval(id);
  }, [intervalMs]);
  return now;
}

type Editing = { entry: TimeEntry } | { block: NewBlock } | { suggestion: CalendarSuggestion } | null;

/**
 * Tela principal: a semana (ou um dia) em grade de horários, com os totais
 * por dia e da semana, e a mesma semana em lista.
 */
export function CalendarPage({ api, me }: { api: ApiClient; me: Me }) {
  const timeZone = me.timezone || "America/Sao_Paulo";
  const nowMs = useNow();
  const today = dayOf(nowMs, timeZone);
  const [{ day, view }, setPlace] = useState(() => readUrl(today));
  const [editing, setEditing] = useState<Editing>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const queryClient = useQueryClient();

  useEffect(() => writeUrl(day, view, today), [day, view, today]);

  const monday = mondayOf(day);
  const week = weekDays(monday);
  const from = zonedTime(monday, 0, timeZone);
  const to = zonedTime(addDays(monday, 7), 0, timeZone);
  const entriesQuery = useEntries(api, from, to);
  const entries = entriesQuery.data ?? [];
  const mutations = useEntryMutations(api);
  const suggestionsQuery = useSuggestions(api, from, to);
  const suggestionMutations = useSuggestionMutations(api);

  // O timer muda (play, pause, outra aba): os trechos dele são blocos daqui.
  useEffect(
    () =>
      queryClient.getQueryCache().subscribe((event) => {
        if (
          event.type === "updated" &&
          event.action.type === "success" &&
          event.query.queryKey[0] === TIMER_QUERY_KEY[0]
        ) {
          void queryClient.invalidateQueries({ queryKey: ENTRIES_KEY });
        }
      }),
    [queryClient],
  );

  // Com o timer rodando o bloco cresce: o relógio de 30 s já redesenha.
  const hasRunning = entries.some(isRunning);
  const suggestions = visibleSuggestions(suggestionsQuery.data ?? [], entries, nowMs);
  const weekTotal = week.reduce((sum, d) => sum + minutesOnDay(entries, d, timeZone, nowMs), 0);

  const go = useCallback((next: DayKey, nextView?: CalendarView) => {
    setPlace((p) => ({ day: next, view: nextView ?? p.view }));
  }, []);
  const step = view === "dia" ? 1 : 7;

  // Atalhos: ← e → trocam de semana (ou dia), T volta para hoje.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (editing || e.altKey || e.ctrlKey || e.metaKey) return;
      const t = e.target as HTMLElement | null;
      if (t && (t.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName))) return;
      if (e.key === "ArrowLeft") go(addDays(day, -step));
      else if (e.key === "ArrowRight") go(addDays(day, step));
      else if (e.key === "t" || e.key === "T") go(today);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [day, step, today, editing, go]);

  function onChange({ entry, startMs, endMs }: Change) {
    setNotice(null);
    mutations.update.mutate(
      {
        entry,
        patch: { startedAt: new Date(startMs).toISOString(), endedAt: new Date(endMs).toISOString() },
      },
      {
        onError: (e) =>
          setNotice(
            (e instanceof EntryError && e.code === "overlap" && overlapHint(entries, endMs, timeZone)) || e.message,
          ),
      },
    );
  }

  const connectHref = `${CONNECT_PATH}?${new URLSearchParams({ return_to: window.location.pathname + window.location.search })}`;
  const close = useCallback(() => setEditing(null), []);
  const shownDays = view === "dia" ? [day] : week;

  return (
    <section className="card calendar" aria-labelledby="calendar-title">
      <div className="calendar-toolbar">
        <div className="calendar-nav">
          <button
            type="button"
            className="button"
            onClick={() => go(addDays(day, -step))}
            aria-label={view === "dia" ? "Dia anterior" : "Semana anterior"}
          >
            ‹
          </button>
          <button
            type="button"
            className="button"
            onClick={() => go(today)}
            disabled={week.includes(today) && (view !== "dia" || day === today)}
          >
            Hoje
          </button>
          <button
            type="button"
            className="button"
            onClick={() => go(addDays(day, step))}
            aria-label={view === "dia" ? "Próximo dia" : "Próxima semana"}
          >
            ›
          </button>
          <h2 id="calendar-title">{view === "dia" ? formatLongDay(day) : formatWeek(monday)}</h2>
        </div>
        <div className="calendar-nav">
          <span className="calendar-total" aria-live="polite">
            Semana: <strong>{formatMinutes(weekTotal)}</strong>
          </span>
          <div className="tabs-inline" role="group" aria-label="Visão">
            {(Object.keys(VIEWS) as CalendarView[]).map((v) => (
              <button
                key={v}
                type="button"
                className={v === view ? "tab tab-active" : "tab"}
                aria-pressed={v === view}
                onClick={() => go(day, v)}
              >
                {VIEWS[v]}
              </button>
            ))}
          </div>
          <button
            type="button"
            className="button button-primary"
            onClick={() =>
              setEditing({ block: defaultBlock(week.includes(today) && view !== "dia" ? today : day, timeZone, nowMs) })
            }
          >
            + Lançamento
          </button>
        </div>
      </div>

      {entriesQuery.error && (
        <p className="form-error" role="alert">
          Não foi possível carregar os lançamentos: {entriesQuery.error.message}
        </p>
      )}
      {notice && (
        <p className="form-error calendar-notice" role="alert">
          {notice}{" "}
          <button type="button" className="link" onClick={() => setNotice(null)}>
            Fechar
          </button>
        </p>
      )}

      {view === "lista" ? (
        <WeekList
          days={week}
          entries={entries}
          timeZone={timeZone}
          nowMs={nowMs}
          onOpen={(entry) => setEditing({ entry })}
          onAdd={(d) => setEditing({ block: defaultBlock(d, timeZone, nowMs) })}
        />
      ) : (
        <>
          <p className="muted calendar-hint">
            Arraste num horário vazio para lançar; arraste um bloco para mover e a borda de baixo para mudar o fim.
            {hasRunning && " O bloco com ▶ é o timer rodando."}
            {suggestions.length > 0 && " Os blocos tracejados são reuniões do Outlook: clique para lançar."}
          </p>
          <WeekGrid
            days={shownDays}
            entries={entries}
            timeZone={timeZone}
            nowMs={nowMs}
            onCreate={(startMs, endMs) => setEditing({ block: { startMs, endMs } })}
            onOpen={(entry) => setEditing({ entry })}
            onChange={onChange}
            onPickDay={view === "semana" ? (d) => go(d, "dia") : undefined}
            suggestions={suggestions}
            onOpenSuggestion={(suggestion) => setEditing({ suggestion })}
          />
        </>
      )}

      {editing && "suggestion" in editing && (
        <EntryDialog
          key={editing.suggestion.id}
          api={api}
          timeZone={timeZone}
          block={{ startMs: Date.parse(editing.suggestion.startsAt), endMs: Date.parse(editing.suggestion.endsAt) }}
          mutations={mutations}
          entries={entries}
          connectHref={connectHref}
          onClose={close}
          title="Lançar reunião do Outlook"
          intro={<SuggestionIntro suggestion={editing.suggestion} timeZone={timeZone} />}
          initialDescription={editing.suggestion.subject}
          onCreated={(entry) =>
            suggestionMutations.accept.mutate({ id: editing.suggestion.id, timeEntryId: entry.id })
          }
          extraActions={
            <button
              type="button"
              className="button"
              onClick={() => {
                suggestionMutations.dismiss.mutate(editing.suggestion.id);
                close();
              }}
            >
              Ignorar reunião
            </button>
          }
        />
      )}
      {editing && !("suggestion" in editing) && (
        <EntryDialog
          key={"entry" in editing ? editing.entry.id : `${editing.block.startMs}`}
          api={api}
          timeZone={timeZone}
          entry={"entry" in editing ? editing.entry : undefined}
          block={"block" in editing ? editing.block : undefined}
          mutations={mutations}
          entries={entries}
          connectHref={connectHref}
          onClose={close}
        />
      )}
    </section>
  );
}

/** Resumo da reunião no topo do formulário: o que é, quando, onde e quem marcou. */
function SuggestionIntro({ suggestion, timeZone }: { suggestion: CalendarSuggestion; timeZone: string }) {
  const start = Date.parse(suggestion.startsAt);
  const end = Date.parse(suggestion.endsAt);
  const details = [
    `${formatClock(start, timeZone)}–${formatClock(end, timeZone)}`,
    suggestion.location,
    suggestion.organizer && `organizada por ${suggestion.organizer}`,
  ].filter(Boolean);
  return (
    <p className="muted suggestion-intro">
      <strong>{suggestionTitle(suggestion)}</strong> · {details.join(" · ")}
      {suggestion.webLink && (
        <>
          {" · "}
          <a href={suggestion.webLink} target="_blank" rel="noreferrer">
            abrir no Outlook
          </a>
        </>
      )}
      <br />
      Escolha a issue e ajuste o horário se a reunião não durou o previsto.
    </p>
  );
}
