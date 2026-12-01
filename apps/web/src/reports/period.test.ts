import { formatMinutes, presetPeriod, toRange } from "./period";

// Quarta, 2 de dezembro de 2026.
const today = new Date(2026, 11, 2, 15, 30);

it("calcula semanas de segunda a domingo e meses inteiros", () => {
  expect(presetPeriod("thisWeek", today)).toEqual({ from: "2026-11-30", until: "2026-12-06" });
  expect(presetPeriod("lastWeek", today)).toEqual({ from: "2026-11-23", until: "2026-11-29" });
  expect(presetPeriod("thisMonth", today)).toEqual({ from: "2026-12-01", until: "2026-12-31" });
  expect(presetPeriod("lastMonth", today)).toEqual({ from: "2026-11-01", until: "2026-11-30" });
  // Domingo ainda é da semana que começou na segunda anterior.
  expect(presetPeriod("thisWeek", new Date(2026, 11, 6))).toEqual({ from: "2026-11-30", until: "2026-12-06" });
});

it("transforma as datas num intervalo que inclui o último dia", () => {
  const r = toRange({ from: "2026-12-01", until: "2026-12-01" });
  expect(r).not.toBeNull();
  expect(new Date(r!.to).getTime() - new Date(r!.from).getTime()).toBe(24 * 60 * 60 * 1000);
  expect(new Date(r!.from).getDate()).toBe(1);
  expect(toRange({ from: "2026-12-02", until: "2026-12-01" })).toBeNull();
  expect(toRange({ from: "", until: "2026-12-01" })).toBeNull();
});

it("formata minutos como horas", () => {
  expect(formatMinutes(90)).toBe("1h30");
  expect(formatMinutes(5)).toBe("0h05");
  expect(formatMinutes(605)).toBe("10h05");
});
