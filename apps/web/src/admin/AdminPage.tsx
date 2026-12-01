import type { ApiClient, Me } from "@timetrack/api-client";
import { useState } from "react";
import { ActivitiesAdmin } from "./ActivitiesAdmin";
import { ClosedPeriodAdmin } from "./ClosedPeriodAdmin";
import { TeamsAdmin } from "./TeamsAdmin";
import { UsersAdmin } from "./UsersAdmin";

const TABS = [
  { id: "activities", label: "Atividades" },
  { id: "users", label: "Pessoas" },
  { id: "teams", label: "Equipes" },
  { id: "closed", label: "Período fechado" },
] as const;

type TabId = (typeof TABS)[number]["id"];

/** Administração da organização: atividades internas, pessoas, equipes e período fechado. */
export function AdminPage({ api, me }: { api: ApiClient; me: Me }) {
  const [tab, setTab] = useState<TabId>("activities");

  if (me.role !== "admin") {
    return (
      <section className="card card-error" role="alert">
        Só um admin acessa a administração.
      </section>
    );
  }

  return (
    <>
      <div className="tabs" role="tablist" aria-label="Administração">
        {TABS.map((t) => (
          <button
            key={t.id}
            type="button"
            role="tab"
            aria-selected={tab === t.id}
            className={tab === t.id ? "tab tab-active" : "tab"}
            onClick={() => setTab(t.id)}
          >
            {t.label}
          </button>
        ))}
      </div>
      {tab === "activities" && <ActivitiesAdmin api={api} />}
      {tab === "users" && <UsersAdmin api={api} meId={me.id} />}
      {tab === "teams" && <TeamsAdmin api={api} />}
      {tab === "closed" && <ClosedPeriodAdmin api={api} />}
    </>
  );
}
