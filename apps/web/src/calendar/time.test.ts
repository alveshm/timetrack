import type { TimeEntry } from "@timetrack/api-client";
import { minutesOnDay, overlapHint, segmentsForDay } from "./layout";
import {
  addDays,
  dayOf,
  formatMinutes,
  formatWeek,
  minuteOfDay,
  mondayOf,
  parseClock,
  weekDays,
  zonedTime,
} from "./time";

const SP = "America/Sao_Paulo";

it("converte horário de parede no fuso do perfil para instante e volta", () => {
  const ms = zonedTime("2026-12-01", 9 * 60, SP);
  expect(new Date(ms).toISOString()).toBe("2026-12-01T12:00:00.000Z");
  expect(dayOf(ms, SP)).toBe("2026-12-01");
  expect(minuteOfDay(ms, SP)).toBe(540);
  // 23h em São Paulo já é o dia seguinte em UTC.
  expect(dayOf(Date.parse("2026-12-02T02:00:00Z"), SP)).toBe("2026-12-01");
  // Meia-noite do dia seguinte.
  expect(new Date(zonedTime("2026-12-01", 24 * 60, SP)).toISOString()).toBe("2026-12-02T03:00:00.000Z");
});

it("acerta o deslocamento em dia de horário de verão", () => {
  // Lisboa adianta o relógio às 01:00 UTC de 29/03/2026.
  expect(new Date(zonedTime("2026-03-29", 12 * 60, "Europe/Lisbon")).toISOString()).toBe("2026-03-29T11:00:00.000Z");
  expect(new Date(zonedTime("2026-03-28", 12 * 60, "Europe/Lisbon")).toISOString()).toBe("2026-03-28T12:00:00.000Z");
});

it("monta a semana de segunda a domingo", () => {
  expect(mondayOf("2026-12-01")).toBe("2026-11-30");
  expect(mondayOf("2026-12-06")).toBe("2026-11-30");
  expect(mondayOf("2026-11-30")).toBe("2026-11-30");
  expect(weekDays("2026-11-30")).toEqual([
    "2026-11-30",
    "2026-12-01",
    "2026-12-02",
    "2026-12-03",
    "2026-12-04",
    "2026-12-05",
    "2026-12-06",
  ]);
  expect(addDays("2026-12-31", 1)).toBe("2027-01-01");
  expect(formatWeek("2026-11-30")).toBe("30/11 a 06/12");
});

it("lê horários e formata durações", () => {
  expect(parseClock("09:30")).toBe(570);
  expect(parseClock("9:05")).toBe(545);
  expect(parseClock("24:00")).toBe(1440);
  expect(parseClock("24:01")).toBeNull();
  expect(parseClock("10:60")).toBeNull();
  expect(parseClock("")).toBeNull();
  expect(formatMinutes(150)).toBe("2h30");
  expect(formatMinutes(120)).toBe("2h");
  expect(formatMinutes(0)).toBe("0h");
  expect(formatMinutes(44.6)).toBe("0h45");
});

function entry(startedAt: string, endedAt: string | null): TimeEntry {
  return {
    id: startedAt,
    jiraIssue: { key: "PROJ-1", summary: "Login", projectKey: "PROJ" },
    startedAt,
    endedAt,
    durationMin: null,
    description: "",
    source: "manual",
    status: "draft",
    version: 1,
    createdAt: startedAt,
    updatedAt: startedAt,
  };
}

it("divide o bloco que passa da meia-noite e soma os dias", () => {
  // 22:00 de 01/12 até 02:00 de 02/12 em São Paulo.
  const e = entry("2026-12-02T01:00:00Z", "2026-12-02T05:00:00Z");
  const [first] = segmentsForDay([e], "2026-12-01", SP, 0);
  const [second] = segmentsForDay([e], "2026-12-02", SP, 0);
  expect(first).toMatchObject({ startMin: 22 * 60, endMin: 24 * 60, clippedStart: false, clippedEnd: true });
  expect(second).toMatchObject({ startMin: 0, endMin: 2 * 60, clippedStart: true, clippedEnd: false });
  expect(minutesOnDay([e], "2026-12-01", SP, 0)).toBe(120);
  expect(minutesOnDay([e], "2026-12-02", SP, 0)).toBe(120);
  expect(segmentsForDay([e], "2026-12-03", SP, 0)).toEqual([]);
});

it("conta o timer rodando até agora", () => {
  const running = entry("2026-12-01T12:00:00Z", null);
  const now = Date.parse("2026-12-01T13:15:00Z");
  expect(minutesOnDay([running], "2026-12-01", SP, now)).toBe(75);
  expect(segmentsForDay([running], "2026-12-01", SP, now)[0]).toMatchObject({ startMin: 540, endMin: 615 });
});

it("explica a sobreposição com o timer rodando", () => {
  const running = entry("2026-12-01T19:40:00Z", null);
  const done = entry("2026-12-01T12:00:00Z", "2026-12-01T13:00:00Z");
  expect(overlapHint([done, running], Date.parse("2026-12-03T14:00:00Z"), SP)).toBe(
    "O timer está rodando desde 16:40 e nada pode ser lançado depois disso. Pause ou pare o timer antes.",
  );
  expect(overlapHint([done, running], Date.parse("2026-12-01T13:00:00Z"), SP)).toBeNull();
  expect(overlapHint([done], Date.parse("2026-12-03T14:00:00Z"), SP)).toBeNull();
});
