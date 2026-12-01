# Administração (M07)

Quem tem o papel **admin** vê o menu **Administração** (`/admin`) com três abas.
Todas as ações ficam em `audit_log` (quem fez, quando, antes e depois).

## Atividades internas

Para trabalho sem issue no Jira, como reunião interna ou treinamento. Todas as
pessoas veem as atividades ativas (`GET /api/v1/activities`) para lançar horas
nelas; só o admin cadastra, renomeia, marca como cobrável e desativa.

Atividades não são apagadas, porque lançamentos antigos apontam para elas.
Desativada, a atividade some da escolha de quem lança, mas continua nos
lançamentos e relatórios.

## Pessoas

- Quem entra com a conta Microsoft é cadastrado sozinho no primeiro acesso (a
  primeira pessoa da organização vira admin).
- O admin pode **cadastrar antes**, com e-mail, nome e papel. No primeiro login
  com o mesmo e-mail a conta Microsoft é ligada a esse cadastro. Até lá a pessoa
  aparece como "Ainda não entrou".
- **Desativar** encerra as sessões da pessoa na hora e impede novos logins.
- O admin não pode tirar o próprio papel de admin nem se desativar, para a
  organização não ficar sem admin. Outro admin pode.
- Se o registro de app no Entra ID usar App Roles (ver [login.md](login.md)), o
  papel que vem no token a cada login substitui o definido na tela.

## Equipes

Uma equipe junta pessoas; quem está marcado como **Gestor** nela vê e aprova as
horas dos membros na aprovação semanal (M15). Ser gestor de uma equipe não muda
o papel da pessoa. Apagar uma equipe só desfaz os vínculos: as pessoas ficam.

## API

| Rota | Quem |
| --- | --- |
| `GET /activities` | todos (só ativas); admin com `?includeInactive=true` vê todas |
| `POST /activities`, `PATCH /activities/{id}` | admin |
| `GET/POST /users`, `PATCH /users/{id}` | admin |
| `GET/POST /teams`, `PATCH/DELETE /teams/{id}` | admin |
| `PUT/DELETE /teams/{id}/members/{userId}` | admin |

Toda query filtra pela organização da sessão: um id de outra organização
responde 404 (teste em `backend/internal/api/admin_test.go`).
