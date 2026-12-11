# Timer de play e pause

A pessoa escolhe uma issue do Jira (ou uma atividade interna), aperta play e o
tempo começa a contar. Cada trecho entre play e pause vira um lançamento no
calendário, com o horário exato. O estado mora no servidor: fechar a aba,
trocar de computador ou abrir no celular mostra o mesmo timer.

## Como funciona

| Ação | O que acontece |
| --- | --- |
| **Play** | Cria um lançamento com `source = 'timer'`, `startedAt` agora e `endedAt` vazio. No calendário ele aparece como um bloco aberto. |
| **Pause** | Grava `endedAt` agora. O trecho vira um lançamento normal e a issue continua na barra. |
| **Continuar** | Play sem issue (`{}`): abre outro trecho na mesma issue. A sessão continua e o tempo corrido soma os trechos. |
| **Trocar de issue** | Play em outra issue fecha o trecho atual e abre um na nova. Só existe um timer rodando por pessoa. |
| **Parar** | Fecha o trecho aberto e limpa a barra. O próximo play começa do zero. |

- Trechos com menos de 1 minuto são descartados ao fechar (o Jira não aceita
  worklog menor). A resposta traz `discardedShortSegment: true`.
- Os horários são gravados em segundos inteiros; o arredondamento de 15 minutos
  vale só para blocos desenhados à mão.
- Um timer rodando vale até o infinito no banco: se a pessoa já tem um
  lançamento agora ou mais tarde, o play dá 409 `overlap`.
- O trecho aberto pode ter a issue, a descrição e o início trocados pelo
  calendário (`PATCH /time-entries/{id}`); o fim só muda pelo timer.
- Play repetido na issue que já está rodando (duas abas, clique duplo) não muda
  nada. Duas abas apertando ao mesmo tempo esperam uma pela outra (trava
  consultiva por pessoa no Postgres).

## Rotas

Todas em `/api/v1`, com sessão; as que mudam algo precisam de `X-CSRF-Token`.
Todas devolvem um `TimerState` (contrato em `api/openapi.yaml`).

| Rota | Para quê |
| --- | --- |
| `GET /timer` | Estado atual: `idle`, `running` (com o trecho em `entry`) ou `paused` |
| `POST /timer/start` | Play: `{"jiraIssueKey": "PROJ-1"}`, `{"activityId": "..."}` ou `{}` para continuar |
| `POST /timer/pause` | Pause |
| `POST /timer/stop` | Parar |
| `GET /timer/events` | Server-Sent Events: um evento `timer` com o `TimerState` ao conectar e a cada mudança |

O tempo corrido na barra é `accumulatedSec + (agora - entry.startedAt)`. O
`serverTime` de cada resposta corrige o relógio do navegador.

## Tempo real entre abas e aparelhos

Gatilhos em `timers` e `time_entries` (só trechos do timer) fazem
`pg_notify('timer_changed', <id da pessoa>)`. A API mantém uma conexão com
`LISTEN timer_changed` (`api.TimerHub`) e acorda os fluxos de
`GET /timer/events` daquela pessoa, que releem o estado e mandam. Como o aviso
sai do banco, funciona com várias réplicas da API e com mudanças feitas pelo
worker. Se a conexão de escuta cair, o hub reconecta e manda o estado de novo
para todo mundo.

O fluxo manda `: ping` a cada 25 s e fecha depois de 10 minutos; o
`EventSource` do navegador reconecta sozinho (e a sessão é conferida de novo).
Ao encerrar, a API fecha os fluxos antes de esperar as requisições. O nginx da
web já repassa sem buffer (`proxy_buffering off`).

## Timer esquecido

O job `watch_timers` do worker roda a cada minuto:

- trecho rodando há mais que `TIMER_FORGOTTEN_AFTER` (padrão `4h`): marca
  `forgottenAt` uma vez por trecho; a barra mostra o aviso e uma notificação do
  navegador (se a pessoa permitiu ao dar o primeiro play). O aviso pelo Teams
  entra na fase 3;
- trecho que passou da meia-noite no fuso da pessoa (`users.timezone`): fecha o
  trecho na meia-noite e deixa o timer pausado com `autoPausedAt`, para a
  pessoa revisar o bloco.

## Banco

Migração `00007_timer.sql`: tabela `timers` (uma linha por pessoa com timer
rodando ou pausado: alvo, descrição, início da sessão e os avisos do job) e os
gatilhos de aviso. Os trechos continuam em `time_entries`. As regras ficam em
`backend/internal/timer`, usadas pela API e pelo worker.

## Na web

`apps/web/src/timer/TimerBar.tsx` é a barra fixa no topo de todas as páginas:
issue atual, tempo corrido, pausar, continuar, parar e "Trocar". Parado, mostra
o seletor de issues (busca por chave, texto ou link; escolher já dá play), uma
lista de atividades internas e até quatro atalhos "Recentes" com os últimos
alvos em que a pessoa lançou horas nos últimos 14 dias (`timer/recent.ts`).
A tecla P pausa e continua de qualquer página. O título da aba mostra o tempo
(`▶ 0:12:03 PROJ-1 · Calendário · Timetrack`).

## Testes

`backend/internal/api/timer_test.go` cobre play, pause, troca, parar, trecho
curto, validações, isolamento entre pessoas, eventos chegando em duas abas (e
não em outra pessoa) e o job de timer esquecido, com relógio controlado
(`api.WithClock`) e o contrato OpenAPI conferido em cada resposta.
