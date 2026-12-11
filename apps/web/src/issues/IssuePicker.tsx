import { keepPreviousData, useQuery } from "@tanstack/react-query";
import type { ApiClient, JiraIssue, JiraIssuePicker } from "@timetrack/api-client";
import { useEffect, useId, useMemo, useRef, useState } from "react";
import { api as defaultApi } from "../api/client";
import { CreateIssueForm } from "./CreateIssueForm";

/** Espera depois da última tecla antes de buscar no Jira. */
export const SEARCH_DEBOUNCE_MS = 250;

/** Mensagens para os códigos de erro do seletor. */
const ERRORS: Record<string, string> = {
  jira_not_configured: "A integração com o Jira ainda não foi configurada neste ambiente.",
  jira_not_connected: "Conecte o Jira para escolher issues.",
  jira_needs_reauth: "Conecte o Jira de novo para escolher issues.",
  jira_other_site: "Esse link é de outro site Jira.",
  jira_link_unknown: "Esse link não aponta para uma issue. Cole o link de uma issue ou digite a chave.",
  jira_unavailable: "O Jira não respondeu. Tente de novo em instantes.",
};

class PickerError extends Error {
  constructor(
    readonly code: string,
    message: string,
  ) {
    super(message);
  }
}

async function fetchPicker(api: ApiClient, q: string, signal: AbortSignal): Promise<JiraIssuePicker> {
  const { data, error, response } = await api.GET("/jira/issues/picker", {
    params: { query: q ? { q } : {} },
    signal,
  });
  if (data) return data;
  const code = error?.code ?? "";
  throw new PickerError(code, ERRORS[code] ?? error?.message ?? `API respondeu ${response.status}`);
}

/** Atrasa um valor até ele parar de mudar por `ms`. */
function useDebounced<T>(value: T, ms: number) {
  const [debounced, setDebounced] = useState(value);
  useEffect(() => {
    const t = setTimeout(() => setDebounced(value), ms);
    return () => clearTimeout(t);
  }, [value, ms]);
  return debounced;
}

type Section = { title: string; issues: JiraIssue[] };

function sectionsOf(data: JiraIssuePicker | undefined, q: string): Section[] {
  if (!data) return [];
  if (q) return [{ title: data.match === "link" ? "Issue do link" : "Resultados", issues: data.results }];
  return [
    { title: "Recentes", issues: data.recent },
    { title: "Atribuídas a você", issues: data.assigned },
  ].filter((s) => s.issues.length > 0);
}

const STATUS_CLASS: Record<JiraIssue["statusCategory"], string> = {
  new: "issue-status-new",
  indeterminate: "issue-status-progress",
  done: "issue-status-done",
};

function IssueLine({ issue }: { issue: JiraIssue }) {
  return (
    <>
      <span className="issue-key">{issue.key}</span>
      <span className="issue-summary">{issue.summary}</span>
      <span className="issue-meta">
        {issue.projectName}
        {issue.status && (
          <>
            {" · "}
            <span className={STATUS_CLASS[issue.statusCategory]}>{issue.status}</span>
          </>
        )}
      </span>
    </>
  );
}

export type IssuePickerProps = {
  api?: ApiClient;
  /** Issue escolhida (controlada por quem usa). */
  value: JiraIssue | null;
  onChange: (issue: JiraIssue | null) => void;
  label?: string;
  /** Endereço para conectar o Jira, mostrado quando a pessoa não conectou. */
  connectHref?: string;
  autoFocus?: boolean;
  /** Oferece criar a issue no Jira quando a busca é por texto (padrão: sim). */
  allowCreate?: boolean;
  /** Esconde o rótulo na tela (continua para leitores de tela). */
  hideLabel?: boolean;
  placeholder?: string;
  className?: string;
};

/**
 * Seletor de issue do Jira para um bloco. Ao abrir mostra as recentes e as
 * atribuídas à pessoa; ao digitar busca por chave (PROJ-123), por texto no
 * título ou pelo link colado de uma issue. Numa busca por texto ou chave, a
 * última opção é criar a issue no Jira com o texto digitado como resumo.
 */
export function IssuePicker({
  api = defaultApi,
  value,
  onChange,
  label = "Issue do Jira",
  connectHref,
  autoFocus,
  allowCreate = true,
  hideLabel = false,
  placeholder = "Chave (PROJ-123), texto ou link da issue",
  className,
}: IssuePickerProps) {
  const rootClass = className ? `issue-picker ${className}` : "issue-picker";
  const labelClass = hideLabel ? "issue-picker-label visually-hidden" : "issue-picker-label";
  const id = useId();
  const listId = `${id}-list`;
  const inputRef = useRef<HTMLInputElement>(null);
  const [text, setText] = useState("");
  const [open, setOpen] = useState(false);
  const [active, setActive] = useState(0);
  // Texto que virou resumo da issue a criar; null com o formulário fechado.
  const [creating, setCreating] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const typed = text.trim();
  const q = useDebounced(typed, SEARCH_DEBOUNCE_MS);

  const { data, error, isFetching } = useQuery({
    queryKey: ["jira", "picker", q],
    queryFn: ({ signal }) => fetchPicker(api, q, signal),
    enabled: open,
    staleTime: q ? 30_000 : 60_000,
    retry: false,
    placeholderData: keepPreviousData,
  });

  // Enquanto a busca não volta, não mostra resultados de outro texto.
  const current = data && (data.query ?? "") === q ? data : undefined;
  const sections = useMemo(() => sectionsOf(current, q), [current, q]);
  const options = useMemo(() => sections.flatMap((s) => s.issues), [sections]);
  const pending = typed !== q || (isFetching && !current);
  // A opção de criar entra depois das issues, quando a busca por texto ou chave terminou.
  const canCreate = allowCreate && !!q && !!current && !pending && current.match !== "link";
  const total = options.length + (canCreate ? 1 : 0);
  const createIndex = canCreate ? options.length : -1;

  useEffect(() => setActive(0), [q, current]);

  function choose(issue: JiraIssue, note: string | null = null) {
    onChange(issue);
    setNotice(note);
    setText("");
    setOpen(false);
  }

  function startCreate() {
    setCreating(q);
    setOpen(false);
  }

  function onKeyDown(e: React.KeyboardEvent<HTMLInputElement>) {
    if (e.key === "ArrowDown") {
      e.preventDefault();
      if (!open) setOpen(true);
      else if (total) setActive((a) => (a + 1) % total);
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      if (total) setActive((a) => (a - 1 + total) % total);
    } else if (e.key === "Enter") {
      if (open && active === createIndex) {
        e.preventDefault();
        startCreate();
      } else if (open && options[active] && !pending) {
        e.preventDefault();
        choose(options[active]);
      }
    } else if (e.key === "Escape") {
      setOpen(false);
    }
  }

  if (value) {
    return (
      <div className={rootClass}>
        <span className={labelClass}>{label}</span>
        <div className="issue-selected">
          {value.url ? (
            <a href={value.url} target="_blank" rel="noreferrer" className="issue-line">
              <IssueLine issue={value} />
            </a>
          ) : (
            <span className="issue-line">
              <IssueLine issue={value} />
            </span>
          )}
          <button
            type="button"
            className="button"
            onClick={() => {
              onChange(null);
              setNotice(null);
              setOpen(true);
              setTimeout(() => inputRef.current?.focus());
            }}
          >
            Trocar
          </button>
        </div>
        {notice && (
          <p className="muted" role="status">
            {notice}
          </p>
        )}
      </div>
    );
  }

  if (creating !== null) {
    return (
      <div className={rootClass}>
        <span className={labelClass}>{label}</span>
        <CreateIssueForm
          api={api}
          initialSummary={creating}
          onCreated={({ issue, notice }) => {
            setCreating(null);
            choose(issue, notice);
          }}
          onCancel={() => {
            setCreating(null);
            setOpen(true);
            setTimeout(() => inputRef.current?.focus());
          }}
        />
      </div>
    );
  }

  const pickerError = error instanceof PickerError ? error : null;
  const needsConnect = pickerError?.code === "jira_not_connected" || pickerError?.code === "jira_needs_reauth";
  let index = -1;

  return (
    <div className={rootClass}>
      <label htmlFor={id} className={labelClass}>
        {label}
      </label>
      <input
        ref={inputRef}
        id={id}
        type="text"
        role="combobox"
        aria-expanded={open}
        aria-controls={listId}
        aria-autocomplete="list"
        aria-activedescendant={open && active < total ? `${id}-opt-${active}` : undefined}
        autoComplete="off"
        autoFocus={autoFocus}
        placeholder={placeholder}
        value={text}
        onChange={(e) => {
          setText(e.target.value);
          setOpen(true);
        }}
        onFocus={() => setOpen(true)}
        onBlur={() => setTimeout(() => setOpen(false), 150)}
        onKeyDown={onKeyDown}
      />
      {open && (
        <div className="issue-popup">
          {error ? (
            <p className="login-error" role="alert">
              {error.message}
              {needsConnect && connectHref && (
                <>
                  {" "}
                  <a href={connectHref}>Conectar o Jira</a>
                </>
              )}
            </p>
          ) : pending && options.length === 0 ? (
            <p className="muted" role="status">
              Buscando…
            </p>
          ) : current && options.length === 0 ? (
            <p className="muted" role="status">
              {q ? `Nenhuma issue encontrada para “${q}”.` : "Nenhuma issue recente ou atribuída a você."}
            </p>
          ) : null}
          <ul id={listId} role="listbox" aria-label={label} aria-busy={pending}>
            {!error &&
              sections.map((s) => (
                <li key={s.title} role="presentation">
                  <div className="issue-section" role="presentation">
                    {s.title}
                  </div>
                  <ul role="group" aria-label={s.title}>
                    {s.issues.map((issue) => {
                      index++;
                      const i = index;
                      return (
                        <li
                          key={issue.id}
                          id={`${id}-opt-${i}`}
                          role="option"
                          aria-selected={i === active}
                          className={i === active ? "issue-option active" : "issue-option"}
                          onMouseDown={(e) => e.preventDefault()}
                          onMouseEnter={() => setActive(i)}
                          onClick={() => choose(issue)}
                        >
                          <IssueLine issue={issue} />
                        </li>
                      );
                    })}
                  </ul>
                </li>
              ))}
            {!error && canCreate && (
              <li
                id={`${id}-opt-${createIndex}`}
                role="option"
                aria-selected={active === createIndex}
                className={active === createIndex ? "issue-option issue-create-option active" : "issue-option issue-create-option"}
                onMouseDown={(e) => e.preventDefault()}
                onMouseEnter={() => setActive(createIndex)}
                onClick={startCreate}
              >
                + Criar issue “{q}”
              </li>
            )}
          </ul>
        </div>
      )}
    </div>
  );
}
