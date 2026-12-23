import type { ApiClient, Me } from "@timetrack/api-client";
import { useEffect, useState } from "react";
import { AdminPage } from "./admin/AdminPage";
import { api as defaultApi } from "./api/client";
import { CalendarPage } from "./calendar/CalendarPage";
import { LoginPage } from "./auth/LoginPage";
import { useSession } from "./auth/session";
import { JiraIntegration } from "./integrations/JiraIntegration";
import { OutlookIntegration } from "./integrations/OutlookIntegration";
import { Logo, MenuIcon } from "./layout/icons";
import { PageHeader } from "./layout/PageHeader";
import { type PageId, pageOf } from "./layout/pages";
import { isPlainKey } from "./layout/shortcuts";
import { ShortcutsDialog } from "./layout/ShortcutsDialog";
import { Sidebar } from "./layout/Sidebar";
import { useTheme } from "./layout/theme";
import { WorklogSummaryCard } from "./worklogs/WorklogSync";
import { HoursReport } from "./reports/HoursReport";
import { HoursSpreadsheet } from "./reports/HoursSpreadsheet";
import { usePath } from "./navigation";
import { SystemStatus } from "./SystemStatus";
import { TimesheetsPage } from "./timesheets/TimesheetsPage";
import { TimerBar } from "./timer/TimerBar";
import type { OpenTimerEvents } from "./timer/timerState";
import { ToastProvider } from "./ui/ToastProvider";

/** Lê e tira da URL o `?login_error=` que a API manda quando o login falha. */
function useLoginError() {
  const [error] = useState(() => new URLSearchParams(window.location.search).get("login_error"));
  useEffect(() => {
    if (!error) return;
    const url = new URL(window.location.href);
    url.searchParams.delete("login_error");
    window.history.replaceState(null, "", url);
  }, [error]);
  return error;
}

const TITLES: Record<PageId, string> = {
  calendar: "Calendário",
  reports: "Relatórios",
  approval: "Aprovação semanal",
  connections: "Conexões",
  admin: "Administração",
};

function Page({ page, api, me }: { page: PageId; api: ApiClient; me: Me }) {
  switch (page) {
    case "admin":
      return (
        <>
          <PageHeader title="Administração" subtitle="Atividades internas, pessoas, equipes e período fechado." />
          <AdminPage api={api} me={me} />
        </>
      );
    case "approval":
      return (
        <>
          <PageHeader
            title="Aprovação semanal"
            subtitle="Envie a sua semana para aprovação e, se for gestor, revise a semana da equipe."
          />
          <TimesheetsPage api={api} me={me} />
        </>
      );
    case "reports":
      return (
        <>
          <PageHeader
            title="Relatórios"
            subtitle="Horas por projeto, épico, issue ou pessoa, com exportação em CSV, e a sua planilha de horas em Excel."
          />
          <HoursReport api={api} />
          <HoursSpreadsheet api={api} />
        </>
      );
    case "connections":
      return (
        <>
          <PageHeader
            title="Conexões"
            subtitle="Ligue o Jira e a agenda do Outlook e acompanhe o envio das horas."
          />
          <div className="page-grid">
            <JiraIntegration api={api} />
            <OutlookIntegration api={api} />
            <WorklogSummaryCard api={api} />
            <SystemStatus api={api} />
          </div>
        </>
      );
    default:
      return <CalendarPage api={api} me={me} />;
  }
}

export function App({
  api = defaultApi,
  fetchImpl,
  openTimerEvents,
}: {
  api?: ApiClient;
  fetchImpl?: typeof fetch;
  openTimerEvents?: OpenTimerEvents;
}) {
  const session = useSession(api);
  const loginError = useLoginError();
  const path = usePath();
  const page = pageOf(path);
  const { theme, cycle } = useTheme();
  const [menuOpen, setMenuOpen] = useState(false);
  const [showShortcuts, setShowShortcuts] = useState(false);

  // "?" abre a ajuda dos atalhos em qualquer página.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "?" && isPlainKey(e)) {
        e.preventDefault();
        setShowShortcuts(true);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  // Logado, quem cuida do título da aba é a barra do timer (mostra o tempo corrido).
  const loggedIn = !!session.data;
  useEffect(() => {
    if (!loggedIn) document.title = "Timetrack";
  }, [loggedIn]);

  if (session.isPending || session.error || !session.data) {
    let content;
    if (session.isPending) {
      content = <section className="card">Carregando…</section>;
    } else if (session.error) {
      content = (
        <section className="card card-error" role="alert">
          Não foi possível falar com a API: {session.error.message}
        </section>
      );
    } else {
      const returnTo = window.location.pathname + window.location.search;
      content = <LoginPage error={loginError} returnTo={returnTo} fetchImpl={fetchImpl} />;
    }
    return (
      <div className="auth-layout">
        <div className="auth-brand">
          <Logo size={40} />
          <h1>Timetrack</h1>
          <p>Lance as horas do dia no calendário, com o timer e as issues do Jira à mão.</p>
        </div>
        <main className="auth-main">{content}</main>
      </div>
    );
  }

  const me = session.data;
  return (
    <ToastProvider>
      <div className="shell">
        <Sidebar
          me={me}
          page={page}
          theme={theme}
          onCycleTheme={cycle}
          onShowShortcuts={() => setShowShortcuts(true)}
          open={menuOpen}
          onClose={() => setMenuOpen(false)}
          fetchImpl={fetchImpl}
        />
        <div className="main">
          <header className="mobile-bar">
            <button type="button" className="icon-button" aria-label="Abrir menu" onClick={() => setMenuOpen(true)}>
              <MenuIcon />
            </button>
            <Logo size={24} />
            <strong>{TITLES[page]}</strong>
          </header>
          <TimerBar api={api} openEvents={openTimerEvents} me={me} baseTitle={`${TITLES[page]} · Timetrack`} />
          <main className={`page page-${page}`}>
            <Page page={page} api={api} me={me} />
          </main>
        </div>
      </div>
      {showShortcuts && <ShortcutsDialog onClose={() => setShowShortcuts(false)} />}
    </ToastProvider>
  );
}
