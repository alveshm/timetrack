import type { CalendarSuggestion, TimeEntry } from "@timetrack/api-client";
import {
  type CSSProperties,
  type PointerEvent as ReactPointerEvent,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import {
  DAY_MIN,
  FIRST_VISIBLE_HOUR,
  HOUR_PX,
  PX_PER_MIN,
  SLOT_MIN,
  type Segment,
  clamp,
  entryEndMs,
  entrySubtitle,
  entryTitle,
  isLocked,
  isRunning,
  minutesOnDay,
  projectHue,
  segmentsForDay,
  snap,
} from "./layout";
import { type SuggestionSegment, suggestionSegments, suggestionTitle } from "./suggestions";
import {
  type DayKey,
  addDays,
  dayOf,
  formatClock,
  formatDayMonth,
  formatMinuteOfDay,
  formatMinutes,
  formatWeekday,
  minuteOfDay,
  zonedTime,
} from "./time";

/** Quanto o ponteiro precisa andar para virar arrasto (abaixo disso é clique). */
const DRAG_THRESHOLD_PX = 4;

type Drag =
  | { kind: "create"; dayIndex: number; anchorMin: number; curMin: number; moved: boolean; x0: number; y0: number }
  | {
      kind: "move";
      entry: TimeEntry;
      dayIndex0: number;
      min0: number;
      dayIndex: number;
      min: number;
      moved: boolean;
      x0: number;
      y0: number;
    }
  | { kind: "resize"; entry: TimeEntry; dayIndex: number; min: number; moved: boolean; x0: number; y0: number };

export type Change = { entry: TimeEntry; startMs: number; endMs: number };

/** Novo intervalo de um bloco arrastado (move) ou redimensionado (resize). */
function draggedRange(drag: Drag, days: DayKey[], timeZone: string): Change | null {
  if (drag.kind === "create") return null;
  const entry = drag.entry;
  const start = Date.parse(entry.startedAt);
  const end = entryEndMs(entry, start);
  if (drag.kind === "move") {
    const startDay = dayOf(start, timeZone);
    const startMin = minuteOfDay(start, timeZone);
    const newMin = snap(startMin + (drag.min - drag.min0));
    const newStart = zonedTime(addDays(startDay, drag.dayIndex - drag.dayIndex0), newMin, timeZone);
    return { entry, startMs: newStart, endMs: newStart + (end - start) };
  }
  const day = days[drag.dayIndex];
  if (!day) return null;
  let newEnd = zonedTime(day, snap(drag.min), timeZone);
  newEnd = clamp(newEnd, start + SLOT_MIN * 60_000, start + DAY_MIN * 60_000);
  return { entry, startMs: start, endMs: newEnd };
}

/**
 * Grade de horários de um ou mais dias (semana ou dia). Arrastar no vazio
 * desenha um bloco novo; arrastar um bloco move (inclusive para outro dia);
 * a alça de baixo muda o fim. Clique abre o bloco. As reuniões do Outlook
 * aparecem tracejadas por baixo dos blocos; clique abre a sugestão.
 */
export function WeekGrid({
  days,
  entries,
  timeZone,
  nowMs,
  onCreate,
  onOpen,
  onChange,
  onPickDay,
  suggestions = [],
  onOpenSuggestion,
  goalOf,
}: {
  days: DayKey[];
  entries: TimeEntry[];
  timeZone: string;
  nowMs: number;
  onCreate: (startMs: number, endMs: number) => void;
  onOpen: (entry: TimeEntry) => void;
  onChange: (change: Change) => void;
  onPickDay?: (day: DayKey) => void;
  /** Sugestões do Outlook já filtradas (ver visibleSuggestions). */
  suggestions?: CalendarSuggestion[];
  onOpenSuggestion?: (suggestion: CalendarSuggestion) => void;
  /** Meta de minutos do dia (0 sem meta), para a barrinha de progresso do cabeçalho. */
  goalOf?: (day: DayKey) => number;
}) {
  const scroller = useRef<HTMLDivElement>(null);
  const columns = useRef<(HTMLDivElement | null)[]>([]);
  const [drag, setDragState] = useState<Drag | null>(null);
  // Os ouvintes da janela leem o arrasto e as props mais recentes por refs.
  const dragRef = useRef<Drag | null>(null);
  const setDrag = (d: Drag | null) => {
    dragRef.current = d;
    setDragState(d);
  };
  const today = dayOf(nowMs, timeZone);

  useEffect(() => {
    if (scroller.current) scroller.current.scrollTop = FIRST_VISIBLE_HOUR * HOUR_PX - 12;
  }, []);

  /** Dia e minuto (sem arredondar) sob o ponteiro. */
  function pointAt(clientX: number, clientY: number, fallbackDay: number) {
    let dayIndex = fallbackDay;
    columns.current.forEach((col, i) => {
      if (!col) return;
      const r = col.getBoundingClientRect();
      if (r.width > 0 && clientX >= r.left && clientX < r.right) dayIndex = i;
    });
    const col = columns.current[dayIndex];
    const top = col ? col.getBoundingClientRect().top : 0;
    return { dayIndex, min: clamp((clientY - top) / PX_PER_MIN, 0, DAY_MIN) };
  }

  function onColumnDown(e: ReactPointerEvent<HTMLDivElement>, dayIndex: number) {
    if (e.button !== 0 || e.target !== e.currentTarget) return;
    e.preventDefault();
    const { min } = pointAt(e.clientX, e.clientY, dayIndex);
    setDrag({ kind: "create", dayIndex, anchorMin: min, curMin: min, moved: false, x0: e.clientX, y0: e.clientY });
  }

  function onBlockDown(e: ReactPointerEvent<HTMLElement>, entry: TimeEntry, dayIndex: number, resize: boolean) {
    if (e.button !== 0) return;
    e.stopPropagation();
    if (isLocked(entry) || isRunning(entry)) return; // só abre no clique
    e.preventDefault();
    const { min } = pointAt(e.clientX, e.clientY, dayIndex);
    const base = { entry, dayIndex, moved: false, x0: e.clientX, y0: e.clientY };
    setDrag(resize ? { ...base, kind: "resize", min } : { ...base, kind: "move", dayIndex0: dayIndex, min0: min, min });
  }

  function onPointerMove(e: PointerEvent) {
    const drag = dragRef.current;
    if (!drag) return;
    const moved = drag.moved || Math.hypot(e.clientX - drag.x0, e.clientY - drag.y0) >= DRAG_THRESHOLD_PX;
    const p = pointAt(e.clientX, e.clientY, drag.dayIndex);
    if (drag.kind === "create") setDrag({ ...drag, curMin: p.min, moved });
    else setDrag({ ...drag, dayIndex: p.dayIndex, min: p.min, moved });
  }

  function onPointerUp() {
    const d = dragRef.current;
    setDrag(null);
    if (!d) return;
    if (d.kind === "create") {
      const day = days[d.dayIndex];
      if (!day) return;
      let from = snap(Math.min(d.anchorMin, d.curMin));
      let to = snap(Math.max(d.anchorMin, d.curMin));
      if (!d.moved) {
        // Clique no vazio: bloco de 1 hora no quarto de hora clicado.
        from = Math.floor(d.anchorMin / SLOT_MIN) * SLOT_MIN;
        to = Math.min(from + 60, DAY_MIN);
      }
      if (to - from < SLOT_MIN) to = Math.min(from + SLOT_MIN, DAY_MIN);
      if (to <= from) return;
      onCreate(zonedTime(day, from, timeZone), zonedTime(day, to, timeZone));
      return;
    }
    if (!d.moved) {
      onOpen(d.entry);
      return;
    }
    const change = draggedRange(d, days, timeZone);
    if (!change) return;
    const s = Date.parse(d.entry.startedAt);
    const en = entryEndMs(d.entry, s);
    if (change.startMs !== s || change.endMs !== en) onChange(change);
  }

  // Durante o arrasto o ponteiro é acompanhado na janela inteira: o bloco
  // muda de coluna (e de elemento) e o ponteiro pode sair da grade.
  const handlers = useRef({ onPointerMove, onPointerUp });
  handlers.current = { onPointerMove, onPointerUp };
  const dragging = drag !== null;
  useEffect(() => {
    if (!dragging) return;
    const move = (e: PointerEvent) => handlers.current.onPointerMove(e);
    const up = () => handlers.current.onPointerUp();
    const cancel = () => {
      dragRef.current = null;
      setDragState(null);
    };
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", up);
    window.addEventListener("pointercancel", cancel);
    return () => {
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", up);
      window.removeEventListener("pointercancel", cancel);
    };
  }, [dragging]);

  // Durante o arrasto o bloco aparece na posição nova.
  const preview = drag && drag.moved ? draggedRange(drag, days, timeZone) : null;
  const shown = useMemo(
    () =>
      preview
        ? entries.map((e) =>
            e.id === preview.entry.id
              ? {
                  ...e,
                  startedAt: new Date(preview.startMs).toISOString(),
                  endedAt: new Date(preview.endMs).toISOString(),
                }
              : e,
          )
        : entries,
    [entries, preview?.entry.id, preview?.startMs, preview?.endMs], // eslint-disable-line react-hooks/exhaustive-deps
  );

  const createGhost =
    drag?.kind === "create" && drag.moved
      ? {
          dayIndex: drag.dayIndex,
          from: snap(Math.min(drag.anchorMin, drag.curMin)),
          to: snap(Math.max(drag.anchorMin, drag.curMin)),
        }
      : null;

  const nowMin = minuteOfDay(nowMs, timeZone);
  const hours = Array.from({ length: 24 }, (_, h) => h);

  return (
    <div className={`week-grid days-${days.length}`} style={{ "--days": days.length } as CSSProperties}>
      <div className="week-head">
        <div className="week-gutter" />
        {days.map((day) => {
          const total = minutesOnDay(entries, day, timeZone, nowMs);
          const goal = goalOf?.(day) ?? 0;
          // Dia útil que já passou sem bater a meta fica em destaque.
          const state = goal === 0 ? "" : total >= goal ? " goal-met" : day < today ? " goal-short" : "";
          const label = (
            <>
              <span className="week-day-name">{formatWeekday(day)}</span>
              <span className="week-day-date">{formatDayMonth(day)}</span>
              <span className="week-day-total" aria-label={`Total do dia: ${formatMinutes(total)}`}>
                {formatMinutes(total)}
              </span>
              {goal > 0 && (
                <span className="day-progress" aria-hidden="true">
                  <span style={{ width: `${Math.min(100, (total / goal) * 100)}%` }} />
                </span>
              )}
            </>
          );
          return (
            <div
              key={day}
              className={`${day === today ? "week-day today" : "week-day"}${state}`}
              data-testid={`head-${day}`}
            >
              {onPickDay ? (
                <button
                  type="button"
                  className="week-day-button"
                  onClick={() => onPickDay(day)}
                  title="Ver só este dia"
                >
                  {label}
                </button>
              ) : (
                <div className="week-day-button">{label}</div>
              )}
            </div>
          );
        })}
      </div>

      <div className="week-scroll" ref={scroller}>
        <div className="week-body" style={{ height: DAY_MIN * PX_PER_MIN }}>
          <div className="week-gutter">
            {hours.map((h) => (
              <div key={h} className="hour-label" style={{ top: h * HOUR_PX }}>
                {h > 0 && formatMinuteOfDay(h * 60)}
              </div>
            ))}
          </div>
          {days.map((day, dayIndex) => (
            <div
              key={day}
              ref={(el) => {
                columns.current[dayIndex] = el;
              }}
              className={day === today ? "day-column today" : "day-column"}
              data-testid={`column-${day}`}
              aria-label={`Horários de ${formatWeekday(day)} ${formatDayMonth(day)}`}
              onPointerDown={(e) => onColumnDown(e, dayIndex)}
            >
              {suggestionSegments(suggestions, day, timeZone).map((seg) => (
                <SuggestionBlock
                  key={seg.suggestion.id}
                  seg={seg}
                  timeZone={timeZone}
                  onOpen={() => onOpenSuggestion?.(seg.suggestion)}
                />
              ))}
              {segmentsForDay(shown, day, timeZone, nowMs).map((seg) => (
                <Block
                  key={seg.entry.id}
                  seg={seg}
                  timeZone={timeZone}
                  nowMs={nowMs}
                  dragging={preview?.entry.id === seg.entry.id}
                  onDown={(e, resize) => onBlockDown(e, seg.entry, dayIndex, resize)}
                  onOpen={() => onOpen(seg.entry)}
                />
              ))}
              {createGhost && createGhost.dayIndex === dayIndex && createGhost.to > createGhost.from && (
                <div
                  className="entry-ghost"
                  style={{
                    top: createGhost.from * PX_PER_MIN,
                    height: (createGhost.to - createGhost.from) * PX_PER_MIN,
                  }}
                >
                  {formatMinuteOfDay(createGhost.from)}–{formatMinuteOfDay(createGhost.to)}
                </div>
              )}
              {day === today && <div className="now-line" style={{ top: nowMin * PX_PER_MIN }} aria-hidden="true" />}
            </div>
          ))}
        </div>
      </div>
    </div>
  );
}

function Block({
  seg,
  timeZone,
  nowMs,
  dragging,
  onDown,
  onOpen,
}: {
  seg: Segment;
  timeZone: string;
  nowMs: number;
  dragging: boolean;
  onDown: (e: ReactPointerEvent<HTMLElement>, resize: boolean) => void;
  onOpen: () => void;
}) {
  const { entry } = seg;
  const startMs = Date.parse(entry.startedAt);
  const endMs = entryEndMs(entry, nowMs);
  const running = isRunning(entry);
  const locked = isLocked(entry);
  const height = Math.max((seg.endMin - seg.startMin) * PX_PER_MIN, 14);
  const hue = entry.jiraIssue ? projectHue(entry.jiraIssue.projectKey) : null;
  const time = `${formatClock(startMs, timeZone)}–${running ? "agora" : formatClock(endMs, timeZone)}`;
  const duration = formatMinutes((endMs - startMs) / 60_000);
  const classes = [
    "entry-block",
    hue == null ? "entry-activity" : "",
    running ? "entry-running" : "",
    locked ? "entry-locked" : "",
    dragging ? "entry-dragging" : "",
    height < 36 ? "entry-short" : "",
  ]
    .filter(Boolean)
    .join(" ");

  return (
    <div
      role="button"
      tabIndex={0}
      className={classes}
      style={{ top: seg.startMin * PX_PER_MIN, height, ...(hue != null ? { "--hue": hue } : {}) } as CSSProperties}
      aria-label={`${entryTitle(entry)} ${entrySubtitle(entry)}, ${time}, ${duration}${running ? ", timer rodando" : ""}${locked ? ", travado" : ""}`}
      title={`${entryTitle(entry)} ${entrySubtitle(entry)}\n${time} (${duration})${entry.description ? `\n${entry.description}` : ""}`}
      data-entry-id={entry.id}
      onPointerDown={(e) => onDown(e, false)}
      // Bloco travado ou rodando não arrasta: abre no clique.
      onClick={() => (locked || running) && onOpen()}
      onKeyDown={(e) => {
        if (e.key === "Enter" || e.key === " ") {
          e.preventDefault();
          onOpen();
        }
      }}
    >
      <span className="entry-key">
        {running && "▶ "}
        {locked && "🔒 "}
        {entryTitle(entry)}
      </span>
      <span className="entry-summary">{entrySubtitle(entry)}</span>
      <span className="entry-time">
        {time} · {duration}
      </span>
      {!locked && !running && !seg.clippedEnd && (
        <span className="entry-resize" aria-hidden="true" onPointerDown={(e) => onDown(e, true)} />
      )}
    </div>
  );
}

function SuggestionBlock({
  seg,
  timeZone,
  onOpen,
}: {
  seg: SuggestionSegment;
  timeZone: string;
  onOpen: () => void;
}) {
  const { suggestion } = seg;
  const startMs = Date.parse(suggestion.startsAt);
  const endMs = Date.parse(suggestion.endsAt);
  const height = Math.max((seg.endMin - seg.startMin) * PX_PER_MIN, 14);
  const time = `${formatClock(startMs, timeZone)}–${formatClock(endMs, timeZone)}`;
  const title = suggestionTitle(suggestion);
  return (
    <div
      role="button"
      tabIndex={0}
      className={height < 36 ? "suggestion-block entry-short" : "suggestion-block"}
      style={{ top: seg.startMin * PX_PER_MIN, height }}
      aria-label={`Sugestão do Outlook: ${title}, ${time}`}
      title={`Reunião do Outlook: ${title}\n${time}${suggestion.location ? `\n${suggestion.location}` : ""}\nClique para lançar ou ignorar`}
      data-suggestion-id={suggestion.id}
      // Não deixa a coluna começar um bloco novo por baixo.
      onPointerDown={(e) => e.stopPropagation()}
      onClick={onOpen}
      onKeyDown={(e) => {
        if (e.key === "Enter" || e.key === " ") {
          e.preventDefault();
          onOpen();
        }
      }}
    >
      <span className="entry-key">{title}</span>
      <span className="entry-time">
        {time} · Outlook
      </span>
    </div>
  );
}
