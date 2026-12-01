import type { ApiClient } from "@timetrack/api-client";
import { useEffect, useState } from "react";
import { api as defaultApi } from "./api/client";
import { LoginPage } from "./auth/LoginPage";
import { UserMenu } from "./auth/UserMenu";
import { useSession } from "./auth/session";
import { JiraIntegration } from "./integrations/JiraIntegration";
import { SystemStatus } from "./SystemStatus";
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
    content = <LoginPage error={loginError} returnTo={returnTo} />;
  } else {
    content = (
      <>
        <JiraIntegration api={api} />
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
      {session.data && <TimerBar api={api} openEvents={openTimerEvents} />}
      <main>{content}</main>
    </div>
  );
}
