# Planilha de horas em Excel

Em **Relatórios**, o card **Planilha de horas** gera a planilha que a empresa
pede, preenchida com as horas do sistema. A pessoa envia o próprio arquivo
`.xlsx` uma vez, e ele vira o modelo dela. O sistema não recria a planilha:
escreve os horários nas células de preencher e devolve o mesmo arquivo, com as
mesmas fórmulas, formatação, listas e proteção.

O modelo é de cada pessoa porque traz o nome dela e os meses que ela já
preencheu à mão. Ele fica só no banco. **Não coloque modelos de verdade no
repositório**, que é público: os testes usam um modelo fictício, montado em
código em `backend/internal/spreadsheet/spreadsheettest`.

![Card da planilha de horas, com dados fictícios](capturas/planilha.png)

## Como usar

1. Envie a planilha (até 4 MB).
2. Marque os meses. Já vêm marcados os que têm horas no sistema e estão vazios
   no modelo. Marcar um mês já preenchido troca as horas dele, e a tela avisa.
   Os meses desmarcados saem como estão no modelo.
3. Diga em que projeto da planilha entram as horas de cada projeto do Jira e de
   cada atividade interna. Dá para ajustar uma issue só. A escolha fica guardada.
4. Baixe a planilha. O nome do arquivo é o do modelo.

## O que o modelo precisa ter

- Uma aba por mês, com o nome do mês (`AGOSTO`, `SETEMBRO`...).
- Um cabeçalho com Status, Data, Entrada e Saída da manhã, Total, Entrada e
  Saída da tarde, Total, Total Geral, Projeto e Observação. Data Saída é
  opcional. A posição das colunas é lida do cabeçalho.
- Uma linha por dia, com a data preenchida. Um dia pode ter mais de uma linha.
- A lista suspensa da coluna Projeto, de onde saem os nomes dos projetos.

## Regras de preenchimento

- **Quais horas.** Só as da própria pessoa, no fuso do perfil dela. Lançamentos
  excluídos e o timer rodando não entram.
- **Linhas.** Lançamentos encostados do mesmo projeto viram um período. Cada
  linha tem um projeto, um período de manhã e um de tarde. Outra pausa, turno da
  noite ou outro projeto vai para outra linha do mesmo dia. Se faltar linha, uma
  nova entra logo abaixo, e os totais, o painel, as validações e a área de
  impressão passam a incluí-la.
- **Manhã e tarde.** O que começa antes do meio-dia e termina até 13:00 é manhã.
  Um período que passa disso é dividido ao meio-dia.
- **Virada do dia.** O turno que passa da meia-noite fica no dia em que começou,
  e o total usa `MOD(saída-entrada,1)`, como nas linhas de turno noturno do
  modelo.
- **Status.** Só é preenchido quando está em branco: `Dia útil`, `Fim de semana`
  ou, em feriado nacional sem horas, `Feriado`. Férias e atestados já escritos
  no modelo ficam. Feriados estaduais e municipais são por conta da pessoa.
- **Observação.** `Manhã: ...; .... Tarde: ....`, com a descrição de cada
  lançamento (ou o título da issue) e a chave, como em `(card PROJ-1)`.
- **Projeto.** Vale a ligação da issue; senão, a do projeto do Jira ou da
  atividade; senão, um projeto da planilha com o mesmo nome do épico, do projeto
  do Jira ou da atividade. Sem projeto, as horas entram com a coluna em branco e
  contam no total do mês, mas não no painel.

## Cálculos

As fórmulas são as do modelo. O arquivo já sai com os resultados gravados, para
aparecer certo em visualizadores que não calculam, e o Excel refaz as contas ao
abrir. Três ajustes são feitos quando o mês é preenchido:

- um total que aponta para a linha de outro dia volta a apontar para a própria
  linha;
- uma linha que recebe horas e está sem a fórmula de total ganha a fórmula das
  outras linhas;
- a tabela do painel por mês e projeto passa a ter espaço para todos os meses.
  No Excel, a área dela pode ficar presa no tamanho antigo e esconder meses.

Se a lista suspensa tem projetos que o painel não soma, a tela marca cada um
como "fora do painel".

## API

| Rota | Para quê |
| --- | --- |
| `GET /spreadsheet` | Modelo, meses, projetos e de onde vêm as horas |
| `PUT /spreadsheet/template?fileName=` | Guarda ou troca o modelo (o corpo é o `.xlsx`) |
| `DELETE /spreadsheet/template` | Apaga o modelo; as ligações ficam |
| `PUT /spreadsheet/links` | Liga (ou desliga) um projeto do Jira, issue ou atividade |
| `GET /spreadsheet/file.xlsx?month=2026-12` | A planilha preenchida (`month` é repetível) |

Tudo é da pessoa da sessão, inclusive para admin.

## Código

- `backend/internal/spreadsheet`: lê e grava o `.xlsx`. `xlsx.go` mexe no XML
  das abas e copia o resto do arquivo sem abrir; `refs.go` ajusta referências;
  `calc.go` calcula as fórmulas usadas no modelo (o que ele não conhece fica com
  o valor que já tinha, até o Excel recalcular); `template.go`, `fill.go` e
  `rows.go` têm as regras acima.
- `backend/internal/api/spreadsheet.go`: rotas e escolha do projeto.
- Tabelas `spreadsheet_templates` e `spreadsheet_links` (migração 00017).
- `apps/web/src/reports/HoursSpreadsheet.tsx`: a tela.

O nginx do frontend aceita corpos de até 5 MB em `/api/` por causa do envio do
modelo.
