import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import type { ApiClient, Spreadsheet, SpreadsheetLink, SpreadsheetMonth } from "@timetrack/api-client";
import { type ReactNode, useRef, useState } from "react";
import { ensureOk, unwrap } from "../admin/common";
import { api as defaultApi } from "../api/client";
import { useToast } from "../ui/toast";
import { formatMinutes } from "./period";
import { groupSources, minutesIn, type SourceGroup } from "./sources";

const KEY = ["spreadsheet"] as const;
const XLSX = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet";

/** "2026-12" -> "dezembro de 2026". */
function monthLabel(month: string) {
  const [y = 0, m = 1] = month.split("-").map(Number);
  return new Date(y, m - 1, 1).toLocaleDateString("pt-BR", { month: "long", year: "numeric" });
}

/**
 * Já vêm marcados os meses com horas no sistema, menos os que a pessoa já tinha
 * preenchido no modelo: esses só são trocados se ela pedir.
 */
function checkedByDefault(m: SpreadsheetMonth) {
  return m.systemMinutes > 0 && m.templateMinutes === 0;
}

export function HoursSpreadsheet({ api = defaultApi }: { api?: ApiClient }) {
  const { data, error, isPending } = useQuery({
    queryKey: KEY,
    queryFn: async () => unwrap(await api.GET("/spreadsheet")),
  });

  return (
    <section className="card spreadsheet">
      <h2>Planilha de horas</h2>
      {isPending ? (
        <p>Carregando…</p>
      ) : error ? (
        <p className="login-error" role="alert">
          Não foi possível carregar a planilha: {error.message}
        </p>
      ) : data.template ? (
        <Ready api={api} data={data} template={data.template} />
      ) : (
        <>
          <p>
            Envie a sua planilha de horas uma vez. O sistema guarda o arquivo como modelo, preenche as abas dos meses
            com as horas lançadas aqui e devolve a mesma planilha, com as mesmas fórmulas e a mesma formatação.
          </p>
          <div className="actions">
            <UploadButton api={api} className="button button-primary">
              Enviar planilha (.xlsx)
            </UploadButton>
          </div>
        </>
      )}
    </section>
  );
}

function UploadButton({ api, className, children }: { api: ApiClient; className: string; children: ReactNode }) {
  const client = useQueryClient();
  const toast = useToast();
  const input = useRef<HTMLInputElement>(null);
  const upload = useMutation({
    mutationFn: async (file: File) =>
      unwrap(
        await api.PUT("/spreadsheet/template", {
          params: { query: { fileName: file.name } },
          headers: { "Content-Type": XLSX },
          // O contrato descreve o arquivo como texto binário; ele vai como está.
          body: file as unknown as string,
          bodySerializer: (body) => body as unknown as BodyInit,
        }),
      ),
    onSuccess: (data) => {
      client.setQueryData(KEY, data);
      toast.show({ message: "Modelo da planilha guardado.", tone: "success" });
    },
  });

  return (
    <>
      <button type="button" className={className} disabled={upload.isPending} onClick={() => input.current?.click()}>
        {upload.isPending ? "Enviando…" : children}
      </button>
      <input
        ref={input}
        type="file"
        hidden
        accept={`.xlsx,${XLSX}`}
        aria-label="Arquivo da planilha"
        onChange={(e) => {
          const file = e.target.files?.[0];
          e.target.value = ""; // para poder escolher o mesmo arquivo de novo
          if (file) upload.mutate(file);
        }}
      />
      {upload.error && (
        <p className="login-error" role="alert">
          Não foi possível usar este arquivo: {upload.error.message}
        </p>
      )}
    </>
  );
}

function Ready({
  api,
  data,
  template,
}: {
  api: ApiClient;
  data: Spreadsheet;
  template: NonNullable<Spreadsheet["template"]>;
}) {
  const client = useQueryClient();
  const toast = useToast();
  // Só o que a pessoa mudou; o resto segue checkedByDefault.
  const [choices, setChoices] = useState<Record<string, boolean>>({});
  const months = data.months.filter((m) => choices[m.month] ?? checkedByDefault(m));

  const remove = useMutation({
    mutationFn: async () => ensureOk(await api.DELETE("/spreadsheet/template")),
    onSuccess: async () => {
      await client.invalidateQueries({ queryKey: KEY });
      toast.show({ message: "Modelo removido. A escolha dos projetos continua guardada." });
    },
    onError: (e) => toast.show({ message: `Não foi possível remover: ${e.message}`, tone: "error" }),
  });

  const replaced = months.filter((m) => m.templateMinutes > 0);
  const href = `/api/v1/spreadsheet/file.xlsx?${new URLSearchParams(months.map((m) => ["month", m.month]))}`;

  return (
    <>
      <div className="spreadsheet-file">
        <p>
          Modelo: <strong>{template.fileName}</strong>{" "}
          <span className="muted">enviado em {new Date(template.uploadedAt).toLocaleDateString("pt-BR")}</span>
        </p>
        <div className="actions">
          <UploadButton api={api} className="button button-sm">
            Trocar modelo
          </UploadButton>
          <button
            type="button"
            className="button button-sm button-ghost"
            disabled={remove.isPending}
            onClick={() => remove.mutate()}
          >
            Remover
          </button>
        </div>
      </div>

      <h3>Meses para preencher</h3>
      <div className="report-table-wrap">
        <table className="report-table">
          <thead>
            <tr>
              <th scope="col">Mês</th>
              <th scope="col" className="num">
                No sistema
              </th>
              <th scope="col" className="num">
                Já no modelo
              </th>
            </tr>
          </thead>
          <tbody>
            {data.months.map((m) => (
              <tr key={m.month}>
                <td>
                  <label className="check">
                    <input
                      type="checkbox"
                      checked={months.includes(m)}
                      onChange={(e) => setChoices((c) => ({ ...c, [m.month]: e.target.checked }))}
                    />
                    {monthLabel(m.month)}
                  </label>
                </td>
                <td className="num">{formatMinutes(m.systemMinutes)}</td>
                <td className="num">{formatMinutes(m.templateMinutes)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {replaced.map((m) => (
        <p key={m.month} className="login-error" role="alert">
          Em {monthLabel(m.month)}, as {formatMinutes(m.templateMinutes)} que já estão no modelo serão trocadas pelas{" "}
          {formatMinutes(m.systemMinutes)} do sistema.
        </p>
      ))}
      <p className="muted">Os meses desmarcados saem como estão no modelo.</p>

      <Projects api={api} data={data} months={months.map((m) => m.month)} />

      <div className="actions">
        {months.length > 0 ? (
          <a className="button button-primary" href={href} download>
            Baixar planilha
          </a>
        ) : (
          <button type="button" className="button button-primary" disabled>
            Baixar planilha
          </button>
        )}
      </div>
    </>
  );
}

/** De onde vêm as horas dos meses marcados e em que projeto da planilha entram. */
function Projects({ api, data, months }: { api: ApiClient; data: Spreadsheet; months: string[] }) {
  const client = useQueryClient();
  const toast = useToast();
  const link = useMutation({
    mutationFn: async (body: SpreadsheetLink) => ensureOk(await api.PUT("/spreadsheet/links", { body })),
    onMutate: (body) => {
      // A lista já mostra a escolha enquanto a API responde.
      client.setQueryData<Spreadsheet>(KEY, (old) => {
        if (!old) return old;
        const rest = old.links.filter((l) => l.kind !== body.kind || l.ref !== body.ref);
        return { ...old, links: body.project ? [...rest, body] : rest };
      });
    },
    onError: (e) => toast.show({ message: `Não foi possível guardar a escolha: ${e.message}`, tone: "error" }),
    onSettled: () => client.invalidateQueries({ queryKey: KEY }),
  });

  const groups = groupSources(data.sources, months);
  if (groups.length === 0) return null;

  const used = data.sources.filter((s) => minutesIn(s, months) > 0);
  const missing = used.filter((s) => !s.project).reduce((n, s) => n + minutesIn(s, months), 0);
  const outside = data.projects.filter((p) => !p.inPanel && used.some((s) => s.project === p.name));

  return (
    <>
      <h3>Projetos na planilha</h3>
      <p className="muted">
        Escolha em que projeto da planilha entram as horas de cada projeto do Jira e de cada atividade. A escolha fica
        guardada.
      </p>
      {groups.map((g) => (
        <ProjectGroup key={`${g.kind}:${g.ref}`} group={g} data={data} months={months} onLink={link.mutate} />
      ))}
      {missing > 0 && (
        <p className="login-error" role="alert">
          {formatMinutes(missing)} ainda sem projeto da planilha: entram no total do mês, mas com a coluna Projeto em
          branco e fora do painel por projeto.
        </p>
      )}
      {outside.map((p) => (
        <p key={p.name} className="muted">
          O painel do seu modelo não soma o projeto {p.name}: as horas dele aparecem na aba do mês, mas não no painel.
        </p>
      ))}
    </>
  );
}

function ProjectGroup({
  group,
  data,
  months,
  onLink,
}: {
  group: SourceGroup;
  data: Spreadsheet;
  months: string[];
  onLink: (link: SpreadsheetLink) => void;
}) {
  const linked = (kind: SpreadsheetLink["kind"], ref: string) =>
    data.links.find((l) => l.kind === kind && l.ref === ref)?.project ?? "";

  const select = (kind: SpreadsheetLink["kind"], ref: string, label: string, empty: string) => (
    <select
      aria-label={label}
      value={linked(kind, ref)}
      onChange={(e) => onLink({ kind, ref, project: e.target.value || null })}
    >
      <option value="">{empty}</option>
      {data.projects.map((p) => (
        <option key={p.name} value={p.name}>
          {p.name}
          {p.inPanel ? "" : " (fora do painel)"}
        </option>
      ))}
    </select>
  );

  // Sem escolha, o nome igual (do épico, do projeto ou da atividade) decide.
  const byName = [...new Set(group.sources.filter((s) => s.via === "name").map((s) => s.project))];
  const empty =
    byName.length === 0 ? "Escolha o projeto" : byName.length === 1 ? `Pelo nome: ${byName[0]}` : "Pelo nome do épico";

  return (
    <div className="spreadsheet-group">
      <div className="spreadsheet-row">
        <span>
          {group.label} <span className="muted">{formatMinutes(group.minutes)}</span>
        </span>
        {select(group.kind, group.ref, `Projeto da planilha para ${group.label}`, empty)}
      </div>
      {group.kind === "project" && (
        <details>
          <summary>Ajustar por issue ({group.sources.length})</summary>
          {group.sources.map((s) => {
            const issue = s.issue!;
            return (
              <div className="spreadsheet-row" key={issue.key}>
                <span>
                  {issue.key} {issue.summary} <span className="muted">{formatMinutes(minutesIn(s, months))}</span>
                </span>
                {select(
                  "issue",
                  issue.key,
                  `Projeto da planilha para ${issue.key}`,
                  s.project && s.via !== "issue" ? `Igual ao projeto: ${s.project}` : "Igual ao projeto do Jira",
                )}
              </div>
            );
          })}
        </details>
      )}
    </div>
  );
}
