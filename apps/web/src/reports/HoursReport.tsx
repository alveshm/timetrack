import { keepPreviousData, useQuery } from "@tanstack/react-query";
import type { ApiClient, HoursReport as Report, HoursReportRow, ReportDimension, ReportScope } from "@timetrack/api-client";
import { useState } from "react";
import { api as defaultApi } from "../api/client";
import { formatMinutes, PRESETS, presetPeriod, toRange, type Period, type Preset } from "./period";

/** Agrupamentos oferecidos na tela, na ordem das colunas. */
const GROUPINGS: { label: string; dims: ReportDimension[] }[] = [
  { label: "Projeto", dims: ["project"] },
  { label: "Projeto e épico", dims: ["project", "epic"] },
  { label: "Projeto e issue", dims: ["project", "issue"] },
  { label: "Épico", dims: ["epic"] },
  { label: "Pessoa", dims: ["user"] },
  { label: "Pessoa e projeto", dims: ["user", "project"] },
  { label: "Pessoa, projeto e épico", dims: ["user", "project", "epic"] },
];

const COLUMN: Record<ReportDimension, string> = {
  user: "Pessoa",
  project: "Projeto",
  epic: "Épico",
  issue: "Issue",
};

const SCOPE: Record<ReportScope, string> = {
  self: "Só as suas horas.",
  teams: "Suas horas e as das equipes em que você é gestor.",
  organization: "Horas de toda a organização.",
};

function cell(row: HoursReportRow, dim: ReportDimension, first: boolean) {
  if (row.activity) {
    // Atividade interna ocupa a primeira coluna de projeto/épico/issue.
    if (dim === "user") return row.user?.name ?? "";
    return first ? `${row.activity.name} (atividade interna)` : "";
  }
  switch (dim) {
    case "user":
      return row.user?.name ?? "";
    case "project":
      return row.project ? `${row.project.name} (${row.project.key})` : "";
    case "epic":
      return row.epic ? `${row.epic.key}${row.epic.summary ? ` ${row.epic.summary}` : ""}` : "Sem épico";
    case "issue":
      return row.issue ? `${row.issue.key} ${row.issue.summary}` : "";
  }
}

async function fetchReport(api: ApiClient, range: { from: string; to: string }, groupBy: ReportDimension[]) {
  const { data, error, response } = await api.GET("/reports/hours", {
    params: { query: { ...range, groupBy } },
  });
  if (!data) throw new Error(error?.message ?? `API respondeu ${response.status}`);
  return data;
}

function csvHref(range: { from: string; to: string }, groupBy: ReportDimension[]) {
  const q = new URLSearchParams(range);
  for (const d of groupBy) q.append("groupBy", d);
  return `/api/v1/reports/hours.csv?${q}`;
}

export function HoursReport({ api = defaultApi, today }: { api?: ApiClient; today?: Date }) {
  const [preset, setPreset] = useState<Preset | "custom">("thisWeek");
  const [period, setPeriod] = useState<Period>(() => presetPeriod("thisWeek", today));
  const [grouping, setGrouping] = useState(0);
  const groupBy = (GROUPINGS[grouping] ?? GROUPINGS[0]!).dims;
  const range = toRange(period);

  const { data, error, isPending, isFetching } = useQuery({
    queryKey: ["reports", "hours", range, groupBy],
    queryFn: () => fetchReport(api, range!, groupBy),
    enabled: range !== null,
    placeholderData: keepPreviousData,
  });

  const choosePreset = (value: string) => {
    if (value === "custom") {
      setPreset("custom");
      return;
    }
    setPreset(value as Preset);
    setPeriod(presetPeriod(value as Preset, today));
  };

  return (
    <section className="card report">
      <h2>Relatório de horas</h2>
      <div className="report-filters">
        <label>
          Período
          <select value={preset} onChange={(e) => choosePreset(e.target.value)}>
            {Object.entries(PRESETS).map(([k, label]) => (
              <option key={k} value={k}>
                {label}
              </option>
            ))}
            <option value="custom">Escolher datas</option>
          </select>
        </label>
        <label>
          De
          <input
            type="date"
            value={period.from}
            onChange={(e) => {
              setPreset("custom");
              setPeriod((p) => ({ ...p, from: e.target.value }));
            }}
          />
        </label>
        <label>
          Até
          <input
            type="date"
            value={period.until}
            onChange={(e) => {
              setPreset("custom");
              setPeriod((p) => ({ ...p, until: e.target.value }));
            }}
          />
        </label>
        <label>
          Agrupar por
          <select value={grouping} onChange={(e) => setGrouping(Number(e.target.value))}>
            {GROUPINGS.map((g, i) => (
              <option key={g.label} value={i}>
                {g.label}
              </option>
            ))}
          </select>
        </label>
      </div>

      {range === null ? (
        <p className="login-error" role="alert">
          A data final precisa ser igual ou depois da inicial.
        </p>
      ) : isPending ? (
        <p>Carregando…</p>
      ) : error ? (
        <p className="login-error" role="alert">
          Não foi possível carregar o relatório: {error.message}
        </p>
      ) : (
        <ReportTable report={data} busy={isFetching} csv={csvHref(range, groupBy)} />
      )}
    </section>
  );
}

function ReportTable({ report, busy, csv }: { report: Report; busy: boolean; csv: string }) {
  const dims = report.groupBy;
  const firstTarget = dims.findIndex((d) => d !== "user");
  return (
    <>
      <p className="muted">{SCOPE[report.scope]}</p>
      {report.rows.length === 0 ? (
        <p>Nenhuma hora lançada no período.</p>
      ) : (
        <div className="report-table-wrap">
          <table className="report-table" aria-busy={busy}>
            <thead>
              <tr>
                {dims.map((d) => (
                  <th key={d} scope="col">
                    {COLUMN[d]}
                  </th>
                ))}
                <th scope="col" className="num">
                  Horas
                </th>
              </tr>
            </thead>
            <tbody>
              {report.rows.map((row, i) => (
                <tr key={i}>
                  {dims.map((d, j) => (
                    <td key={d}>{cell(row, d, j === firstTarget)}</td>
                  ))}
                  <td className="num">{formatMinutes(row.minutes)}</td>
                </tr>
              ))}
            </tbody>
            <tfoot>
              <tr>
                <th scope="row" colSpan={dims.length}>
                  Total ({report.entryCount} {report.entryCount === 1 ? "lançamento" : "lançamentos"})
                </th>
                <td className="num">{formatMinutes(report.totalMinutes)}</td>
              </tr>
            </tfoot>
          </table>
        </div>
      )}
      <div className="actions">
        <a className="button" href={csv} download>
          Baixar CSV
        </a>
      </div>
    </>
  );
}
