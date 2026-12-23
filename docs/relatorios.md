# Relatórios de horas (M10)

A tela inicial tem o card **Relatório de horas**: escolha o período (esta
semana, semana passada, este mês, mês passado ou datas livres) e o
agrupamento, veja os totais e baixe o CSV. O período vale da meia-noite do
primeiro dia até o fim do último, no fuso do navegador.

A planilha de horas em Excel, na mesma tela, está em [planilha.md](planilha.md).

## API

| Rota | Para quê |
| --- | --- |
| `GET /reports/hours?from=&to=&groupBy=&userId=&projectKey=` | Totais em JSON |
| `GET /reports/hours.csv` (mesmos parâmetros) | O mesmo em CSV |

- `groupBy` é repetível e define colunas e ordem: `user`, `project`, `epic`,
  `issue` (padrão `project`). Ex.: `groupBy=user&groupBy=project`.
- `userId` (repetível) filtra pessoas; `projectKey` filtra um projeto do Jira.
- Intervalo `[from, to)` de até 366 dias.

## Regras

- **Corte nas bordas.** Um bloco que cruza `from` ou `to` conta só a parte de
  dentro. Cada bloco vira minutos inteiros, com o mesmo arredondamento de
  `durationMin`, e as linhas sempre somam `totalMinutes`.
- **Timer rodando e lançamentos excluídos não entram.**
- **Quem vê o quê** (`scope` na resposta):
  - `admin`: toda a organização (`organization`);
  - quem é gestor de alguma equipe (`team_members.is_manager`): a si e aos
    membros dessas equipes (`teams`);
  - os demais: só a si (`self`).
  Pedir em `userId` alguém fora do alcance dá 403 `forbidden`. Nada de outra
  organização aparece, nem para admin.
- **Atividades internas** não têm projeto, épico nem issue: com esses
  agrupamentos elas viram uma linha por atividade (`activity`), depois das
  issues. `projectKey` as tira do relatório.
- **Épico** vem da cópia local do Jira (`jira_issues`), sem chamar o Jira:
  1. a própria issue, se o tipo for `Epic`/`Épico`;
  2. senão o pai; se o pai está na cópia local e não é épico, a issue é
     subtarefa e o épico é o avô;
  3. pai fora da cópia local conta como épico (história → épico, o caso
     comum), com título vazio até ele ser copiado.

  O seletor de issues (M08) grava também o pai (e o avô, nas subtarefas) ao
  copiar uma issue (`cacheAncestors` em `internal/jira/issues.go`), então o
  épico sai com título.

## CSV

UTF-8 com BOM, separado por `;`, vírgula decimal e quebra de linha CRLF, para
abrir direto no Excel em português. Colunas: chave e nome de cada
agrupamento, `Atividade interna` (quando há), `Horas` (duas casas), `Minutos`
e `Lançamentos`; a última linha é o `Total`. Textos que começam com `=`, `+`,
`-` ou `@` ganham um `'` na frente para o Excel não executar fórmulas.

## Testes

`backend/internal/api/reports_test.go` monta um conjunto conhecido (épico,
história, subtarefa, issue sem épico, épico fora da cópia local, atividade,
bloco cruzando a meia-noite, excluído e timer) e confere os totais em cada
agrupamento, o alcance de cada papel, o CSV byte a byte e as validações. As
respostas passam pela validação do contrato, e `TestContractCoverage` agora
cobre também `/reports`.
