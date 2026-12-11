import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import type { ApiClient } from "@timetrack/api-client";
import { useState, type FormEvent } from "react";
import { unwrap } from "./common";

const KEY = ["closed-period"] as const;

/** Fecha as horas da organização até um dia: nada antes dele muda mais. */
export function ClosedPeriodAdmin({ api }: { api: ApiClient }) {
  const queryClient = useQueryClient();
  const current = useQuery({ queryKey: KEY, queryFn: async () => unwrap(await api.GET("/closed-period")) });
  const [date, setDate] = useState("");
  const save = useMutation({
    mutationFn: async (closedThrough: string | null) =>
      unwrap(await api.PUT("/closed-period", { body: { closedThrough } })),
    onSuccess: (data) => {
      queryClient.setQueryData(KEY, data);
      setDate("");
    },
  });
  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (date) save.mutate(date);
  };
  const closed = current.data?.closedThrough;

  return (
    <section className="card" aria-labelledby="closed-title">
      <h2 id="closed-title">Período fechado</h2>
      <p className="muted">
        Lançamentos que começam até o dia escolhido (no fuso de cada pessoa) não podem mais ser criados, alterados nem
        excluídos, mesmo em semanas não aprovadas.
      </p>
      {current.isPending && <p>Carregando…</p>}
      {current.data && (
        <p>{closed ? `Fechado até ${closed.split("-").reverse().join("/")}.` : "Nenhum período fechado."}</p>
      )}
      <form className="inline-form" onSubmit={onSubmit}>
        <label>
          Fechar até
          <input type="date" value={date} onChange={(e) => setDate(e.target.value)} required />
        </label>
        <button type="submit" className="button" disabled={save.isPending}>
          Fechar período
        </button>
        {closed && (
          <button type="button" disabled={save.isPending} onClick={() => save.mutate(null)}>
            Reabrir tudo
          </button>
        )}
      </form>
      {(save.error ?? current.error) && (
        <p className="form-error" role="alert">
          {(save.error ?? current.error)!.message}
        </p>
      )}
    </section>
  );
}
