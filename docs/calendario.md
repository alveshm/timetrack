# Calendário de lançamentos (M11)

A tela inicial (`/`) é o calendário da pessoa logada. Código em
`apps/web/src/calendar`; usa só a API de lançamentos
([lancamentos.md](lancamentos.md)), o seletor de issues ([jira.md](jira.md)) e
o timer ([timer.md](timer.md)), sem rota nova no backend.

![Semana no calendário, com o resumo ao lado](capturas/calendario-semana.png)

Outras capturas em [capturas/](capturas/): tema escuro, copiar a semana
anterior, seletor do timer, resumo com a meta e a visão de dia no celular.

## O que a pessoa faz

| Ação | Como |
| --- | --- |
| Lançar | Arrastar num horário vazio (grade de 15 min) abre o formulário já com dia, início e fim; um clique sugere 1 hora. O seletor de issues abre focado, com as recentes e as atribuídas. O botão **Lançamento** (ou N) e o **+ Adicionar** da lista fazem o mesmo sem arrastar. |
| Mover | Arrastar o bloco, inclusive para outro dia da semana. |
| Mudar o fim | Arrastar a borda de baixo do bloco. |
| Editar ou excluir | Clicar no bloco (ou Enter com ele focado): troca issue ou atividade, horários e descrição; excluir pede confirmação e mostra um aviso com **Desfazer** (cria o bloco de novo). |
| Duplicar | **Duplicar** no formulário abre um bloco novo com a mesma issue ou atividade e descrição, logo depois do original e com a mesma duração. |
| Copiar a semana anterior | **Copiar semana anterior** lista os blocos fechados da semana anterior levados para o mesmo dia da semana e horário (no fuso do perfil). Os que caem em cima de um bloco que já existe, ou depois do início do timer rodando, ficam de fora; a pessoa desmarca o que não quer. Vai tudo num `POST /time-entries/bulk` (tudo ou nada) e o aviso oferece **Desfazer** (exclui os blocos criados). |
| Continuar no timer | **▶ Timer nesta issue** no formulário chama `POST /timer/start`. |
| Navegar | ‹ e › (ou as setas do teclado), **Hoje** (ou T); S, D e L trocam para semana, dia e lista. Clicar no dia da semana abre a visão do dia. A tecla ? mostra todos os atalhos. |
| Lista | Mesma semana em tabela, dia a dia, com total por dia. |

Os totais do dia e da semana ficam sempre visíveis e contam o timer rodando
até agora. Abaixo do total de cada dia útil, uma barrinha mostra quanto da meta
do dia já foi lançado: verde quando bateu, âmbar num dia que já passou sem
bater. Blocos têm a cor do projeto do Jira; atividades internas ficam
cinza. O bloco do timer rodando cresce sozinho e só abre no clique; blocos
enviados ou aprovados aparecem com cadeado e abrem só para leitura.

## Resumo da semana

Ao lado do calendário (abaixo dele em telas até 1280 px) fica o painel
`calendar/WeekSummary.tsx`, calculado com os blocos já carregados:

- **Meta da semana**: total, meta, quanto falta e uma barra por dia. A meta é
  da pessoa e fica no navegador (`localStorage`, `prefs/goals.ts`): 8 h por
  dia útil, de segunda a sexta, por padrão; "Ajustar" muda as horas e os dias.
- **Aprovação**: situação da semana (`GET /timesheets/{weekStart}`) e o botão
  **Enviar semana para aprovação**; o aviso oferece **Desfazer** (`withdraw`).
- **Por projeto** e **Onde foi o tempo** (as cinco issues ou atividades com
  mais horas), nas cores dos blocos.
- **Envio ao Jira**: quantos blocos já estão no Jira, na fila ou parados.

## Regras do cliente

- **Fuso do perfil.** Tudo é mostrado e gravado no fuso de `Me.timezone`, não
  no do navegador (`calendar/time.ts` converte com `Intl`). A semana vai de
  segunda a domingo e o calendário pede `GET /time-entries` da semana inteira,
  mesmo na visão do dia.
- **Fim antes do início** no formulário significa que o bloco passa da
  meia-noite e termina no dia seguinte. Um bloco assim aparece dividido nos
  dois dias.
- **Otimista.** Mover, redimensionar, editar e excluir mudam a tela na hora e
  voltam atrás se a API recusar, com a mensagem no topo do calendário
  (sobreposição, bloco travado, versão velha). Com o timer rodando, a API não
  aceita nada depois do início dele; o aviso explica isso.
- **`If-Match`** vai com a `version` do bloco em todo PATCH e DELETE;
  **`Idempotency-Key`** é gerada ao abrir o formulário de um bloco novo.
- **Timer.** Quando o estado do timer muda (play, pause, outra aba), o
  calendário recarrega os blocos da semana.
- A URL guarda o lugar: `?dia=2026-12-03&visao=dia` (`semana`, `dia` ou `lista`).
- **Reuniões do Outlook** (M14, [outlook.md](outlook.md)) aparecem tracejadas
  por baixo dos blocos, nas visões de semana e dia, e não contam nos totais.
  Clique abre o formulário com o horário e o assunto da reunião ("Lançar
  reunião do Outlook"); salvar cria o lançamento e marca a sugestão como
  aceita, "Ignorar reunião" a esconde. O calendário busca sugestões a cada
  60 s (`calendar/suggestions.ts`) e esconde as que já têm lançamento cobrindo
  metade da reunião.

## Testes

`CalendarPage.test.tsx` monta a tela com uma API falsa e simula o ponteiro
(o jsdom não tem `PointerEvent`; `src/test/setup.ts` cria um). As colunas
recebem posição falsa em `layoutColumns()`. `time.test.ts` cobre fuso, horário
de verão, semana e blocos que passam da meia-noite.
