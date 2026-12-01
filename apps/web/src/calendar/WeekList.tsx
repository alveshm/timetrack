import type { TimeEntry } from "@timetrack/api-client";
import { entryEndMs, entrySubtitle, entryTitle, isLocked, isRunning, minutesOnDay } from "./layout";
import { type DayKey, dayOf, formatClock, formatDayMonth, formatMinutes, formatWeekday } from "./time";

/**
 * Lista da semana: os mesmos blocos em tabela, dia a dia, para quem prefere
 * digitar horas. Cada linha abre o bloco; cada dia tem "Adicionar".
 */
export function WeekList({
  days,
  entries,
  timeZone,
  nowMs,
  onOpen,
  onAdd,
}: {
  days: DayKey[];
  entries: TimeEntry[];
  timeZone: string;
  nowMs: number;
  onOpen: (entry: TimeEntry) => void;
  onAdd: (day: DayKey) => void;
}) {
  return (
    <div className="table-wrap">
      <table className="admin-table week-list">
        <thead>
          <tr>
            <th scope="col">Horário</th>
            <th scope="col">Issue ou atividade</th>
            <th scope="col">Descrição</th>
            <th scope="col" className="num">
              Duração
            </th>
          </tr>
        </thead>
        {days.map((day) => {
          const items = entries.filter((e) => dayOf(Date.parse(e.startedAt), timeZone) === day);
          const total = minutesOnDay(entries, day, timeZone, nowMs);
          return (
            <tbody key={day} aria-label={`${formatWeekday(day)} ${formatDayMonth(day)}`}>
              <tr className="week-list-day">
                <th scope="rowgroup" colSpan={3}>
                  {formatWeekday(day)} {formatDayMonth(day)}
                  <button type="button" className="link week-list-add" onClick={() => onAdd(day)}>
                    + Adicionar
                  </button>
                </th>
                <td className="num">{formatMinutes(total)}</td>
              </tr>
              {items.length === 0 && (
                <tr>
                  <td colSpan={4} className="muted">
                    Nada lançado.
                  </td>
                </tr>
              )}
              {items.map((e) => {
                const start = Date.parse(e.startedAt);
                const end = entryEndMs(e, nowMs);
                return (
                  <tr key={e.id} className="week-list-row" onClick={() => onOpen(e)}>
                    <td>
                      <button type="button" className="link" onClick={() => onOpen(e)}>
                        {formatClock(start, timeZone)}–{isRunning(e) ? "agora" : formatClock(end, timeZone)}
                      </button>
                    </td>
                    <td>
                      <strong>{entryTitle(e)}</strong> <span className="muted">{entrySubtitle(e)}</span>
                      {isLocked(e) && <span className="muted"> · travado</span>}
                    </td>
                    <td>{e.description}</td>
                    <td className="num">{formatMinutes((end - start) / 60_000)}</td>
                  </tr>
                );
              })}
            </tbody>
          );
        })}
      </table>
    </div>
  );
}
