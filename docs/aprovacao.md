# Aprovação semanal (M15)

A pessoa envia a semana; um gestor da equipe dela aprova ou devolve com um
comentário. Semana enviada ou aprovada fica travada. O admin também pode
fechar um período inteiro. Tela: **Aprovação semanal** (`/aprovacao`); período
fechado em **Administração > Período fechado**.

## A semana

Vai de segunda 00:00 até a segunda seguinte 00:00 no fuso da pessoa
(`users.timezone`). Um bloco pertence à semana em que **começa**. O fuso usado
no envio fica guardado em `timesheets.timezone`, para a trava não mudar se a
pessoa trocar de fuso depois. Nas rotas, a semana é a data da segunda-feira
(`2026-11-30`); outra data dá 400.

| Situação | O que significa | Blocos |
| --- | --- | --- |
| `draft` | Ainda não enviada (sem linha em `timesheets`) | livres |
| `submitted` | Enviada, esperando o gestor | travados (`submitted`) |
| `approved` | Aprovada | travados (`approved`) |
| `returned` | Devolvida com comentário | livres (`draft`) |

## Rotas

| Rota | Quem | Para quê |
| --- | --- | --- |
| `GET /timesheets/{semana}` | a pessoa | Situação, total e blocos da própria semana |
| `POST /timesheets/{semana}/submit` | a pessoa | Envia (ou reenvia uma devolvida) |
| `POST /timesheets/{semana}/withdraw` | a pessoa | Cancela o envio enquanto ninguém aprovou |
| `GET /team-timesheets?weekStart=` | gestor, admin | Semana de cada pessoa que pode revisar |
| `GET /team-timesheets/{pessoa}/{semana}` | gestor, admin | A semana com os blocos |
| `POST /team-timesheets/{pessoa}/{semana}/approve` | gestor, admin | Aprova (comentário opcional) |
| `POST /team-timesheets/{pessoa}/{semana}/return` | gestor, admin | Devolve; comentário obrigatório |
| `GET /closed-period` | todos | Até que dia está fechado |
| `PUT /closed-period` | admin | Fecha até um dia, ou `null` para reabrir |

Erros de situação são 409: `already_submitted`, `already_approved`,
`not_submitted`, `timer_running` (pare o timer antes de enviar). Semana sem
lançamentos dá 422 `empty_week`.

## Quem aprova

A mesma regra dos relatórios (M10): **admin** revisa a organização toda;
os outros revisam os membros das equipes em que são gestores
(`team_members.is_manager`, marcado em Administração > Equipes). O papel
`manager` sozinho não basta: é preciso ser gestor da equipe. **Ninguém aprova
a própria semana** (403 `self_review`); quem está fora da equipe recebe 403
`forbidden`. Gestor só devolve semana enviada; **só admin devolve uma semana
já aprovada** (para corrigir algo depois). Tudo vai para `audit_log`
(`entity = 'timesheet'` e `'closed_period'`).

## As travas

Quem garante é o banco: o gatilho `time_entries_check_locks` (migração 00009)
recusa criar, alterar ou excluir um bloco que comece numa semana enviada ou
aprovada (`time_entries_week_locked`) ou até o dia fechado pelo admin
(`time_entries_period_closed`). Assim a trava vale também para o timer (M09),
os jobs e rotas futuras, não só para `/time-entries`. A API traduz para 409
`locked` e `period_closed`. Mudar só `status` (o próprio fluxo de aprovação)
passa.

Enviar, aprovar e devolver pegam uma trava consultiva por pessoa
(`pg_advisory_xact_lock(15, hashtext(user_id))`); o gatilho pega a mesma,
compartilhada. Um bloco criado no mesmo instante do envio espera o envio
terminar e aí é recusado, em vez de ficar como rascunho numa semana enviada.

## Testes

`backend/internal/api/timesheets_test.go`: fluxo completo (enviar, travas,
devolver, reenviar, aprovar, admin reabrindo), isolamento (fora da equipe e a
própria semana), timer rodando e período fechado com borda de fuso. As
respostas passam pela validação do contrato OpenAPI.
