import type { ApiClient } from "@timetrack/api-client";
import { useEffect, useState } from "react";
import { AdminPage } from "./admin/AdminPage";
import { api as defaultApi } from "./api/client";
import { CalendarPage } from "./calendar/CalendarPage";
import { LoginPage } from "./auth/LoginPage";
import { UserMenu } from "./auth/UserMenu";
import { useSession } from "./auth/session";
import { JiraIntegration } from "./integrations/JiraIntegration";
import { OutlookIntegration } from "./integrations/OutlookIntegration";
import { WorklogSummaryCard } from "./worklogs/WorklogSync";
import { HoursReport } from "./reports/HoursReport";
import { linkHandler, usePath } from "./navigation";
import { SystemStatus } from "./SystemStatus";
import { TimesheetsPage } from "./timesheets/TimesheetsPage";
import { TimerBar } from "./timer/TimerBar";
import type { OpenTimerEvents } from "./timer/timerState";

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
  const section = path.startsWith("/admin") ? "admin" : path.startsWith("/aprovacao") ? "approval" : "home";

  let content;
  if (session.isPending) {
    content = <section className="card">Carregando…</section>;
  } else if (session.error) {
    content = (
      <section className="card card-error" role="alert">
        Não foi possível falar com a API: {session.error.message}
      </section>
    );
  } else if (!session.data) {
    const returnTo = window.location.pathname + window.location.search;
    content = <LoginPage error={loginError} returnTo={returnTo} fetchImpl={fetchImpl} />;
  } else if (path.startsWith("/admin")) {
    content = <AdminPage api={api} me={session.data} />;
  } else if (path.startsWith("/aprovacao")) {
    content = <TimesheetsPage api={api} me={session.data} />;
  } else {
    content = (
      <>
        <CalendarPage api={api} me={session.data} />
        <HoursReport api={api} />
        <JiraIntegration api={api} />
        <WorklogSummaryCard api={api} />
        <OutlookIntegration api={api} />
        <SystemStatus api={api} />
      </>
    );
  }

  return (
    <div className="app">
      <header className="app-header">
        <div>
          <h1>Timetrack</h1>
          <p>Lançamento de horas por calendário</p>
        </div>
        {session.data && <UserMenu me={session.data} fetchImpl={fetchImpl} />}
      </header>
      {session.data && (
        <nav className="app-nav" aria-label="Principal">
          <a href="/" aria-current={section === "home" ? "page" : undefined} onClick={linkHandler("/")}>
            Início
          </a>
          <a
            href="/aprovacao"
            aria-current={section === "approval" ? "page" : undefined}
            onClick={linkHandler("/aprovacao")}
          >
            Aprovação semanal
          </a>
          {session.data.role === "admin" && (
            <a href="/admin" aria-current={section === "admin" ? "page" : undefined} onClick={linkHandler("/admin")}>
              Administração
            </a>
          )}
        </nav>
      )}
      {session.data && <TimerBar api={api} openEvents={openTimerEvents} />}
      <main>{content}</main>
    </div>
  );
}
