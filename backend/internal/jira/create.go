package jira

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/alveshm/timetrack/backend/internal/auth"
)

// Criar issue no Jira pelo sistema (M12): quando o seletor não acha a issue, a
// pessoa cria uma ali mesmo, com um formulário curto (projeto, tipo, resumo e
// descrição opcional). Tudo vai com o token da própria pessoa, então o Jira
// aplica as permissões dela: só aparecem os projetos onde ela pode criar
// issues, e a issue nasce com ela como relatora.

var (
	// ErrProjectNotFound: o projeto ou o tipo não existe, ou a pessoa não pode
	// criar issues nele.
	ErrProjectNotFound = errors.New("jira: projeto ou tipo de issue não encontrado")
)

// MissingFieldsError: o projeto exige campos que o formulário não conhece
// (campos customizados obrigatórios sem valor padrão). A issue não foi criada;
// CreateURL abre a criação no próprio Jira, com projeto, tipo e resumo já
// preenchidos.
type MissingFieldsError struct {
	Fields    []string
	CreateURL string
}

func (e *MissingFieldsError) Error() string {
	return "jira: o projeto exige campos que o formulário não tem: " + strings.Join(e.Fields, ", ")
}

// RejectedError: o Jira recusou a criação (validação ou permissão). Messages
// são as mensagens do próprio Jira, que podem ser mostradas à pessoa.
type RejectedError struct {
	Messages []string
}

func (e *RejectedError) Error() string {
	return "jira: criação recusada: " + strings.Join(e.Messages, "; ")
}

// IssueType é um tipo de issue que a pessoa pode criar num projeto.
type IssueType struct {
	ID   string
	Name string
}

// Project é um projeto onde a pessoa pode criar issues.
type Project struct {
	ID         string
	Key        string
	Name       string
	IssueTypes []IssueType
}

// maxProjects é quantos projetos a lista traz de uma vez. Com mais que isso, a
// pessoa filtra pelo nome ou pela chave.
const maxProjects = 50

// CreatableProjects lista os projetos onde a pessoa pode criar issues, com os
// tipos de cada um (sem subtarefas, que precisam de uma issue-pai). q filtra
// pelo nome ou pela chave. Erros: os de Client.
func (s *Service) CreatableProjects(ctx context.Context, p auth.Principal, q string) ([]Project, error) {
	c, err := s.Client(ctx, p.UserID)
	if err != nil {
		return nil, err
	}
	query := url.Values{
		"action":     {"create"},
		"expand":     {"issueTypes"},
		"orderBy":    {"name"},
		"maxResults": {strconv.Itoa(maxProjects)},
	}
	if q = strings.TrimSpace(q); q != "" {
		query.Set("query", q)
	}
	var out struct {
		Values []struct {
			ID         string `json:"id"`
			Key        string `json:"key"`
			Name       string `json:"name"`
			IssueTypes []struct {
				ID      string `json:"id"`
				Name    string `json:"name"`
				Subtask bool   `json:"subtask"`
			} `json:"issueTypes"`
		} `json:"values"`
	}
	if err := c.Do(ctx, http.MethodGet, "/rest/api/3/project/search", query, nil, &out); err != nil {
		return nil, err
	}
	projects := make([]Project, 0, len(out.Values))
	for _, v := range out.Values {
		pr := Project{ID: v.ID, Key: v.Key, Name: v.Name, IssueTypes: []IssueType{}}
		for _, it := range v.IssueTypes {
			if !it.Subtask {
				pr.IssueTypes = append(pr.IssueTypes, IssueType{ID: it.ID, Name: it.Name})
			}
		}
		if len(pr.IssueTypes) > 0 {
			projects = append(projects, pr)
		}
	}
	return projects, nil
}

// NewIssue é o que o formulário curto manda.
type NewIssue struct {
	ProjectKey  string
	IssueTypeID string
	Summary     string
	// Description é texto simples; cada linha vira um parágrafo.
	Description string
	// AssignToMe atribui a issue à própria pessoa.
	AssignToMe bool
}

// Created é a issue criada.
type Created struct {
	Issue Issue
	// Assigned diz se a issue ficou atribuída à pessoa. Fica false quando ela
	// não pediu, ou quando pediu e o Jira não deixou (por exemplo, sem a
	// permissão de atribuir issues no projeto).
	Assigned bool
}

// knownFields são os campos que o formulário preenche ou que o Jira preenche
// sozinho. Um campo obrigatório fora daqui bloqueia a criação pelo sistema.
var knownFields = map[string]bool{
	"project": true, "issuetype": true, "summary": true, "description": true,
	"assignee": true, "reporter": true,
}

// CreateIssue cria a issue no Jira com a conta da pessoa e grava a issue na
// cópia local, para os lançamentos e o timer apontarem para ela.
//
// Antes de criar, confere os campos obrigatórios do tipo no projeto: se houver
// algum que o formulário não conhece, devolve *MissingFieldsError sem criar
// nada. Erros: ErrProjectNotFound, *MissingFieldsError, *RejectedError e os de
// Client.
func (s *Service) CreateIssue(ctx context.Context, p auth.Principal, n NewIssue) (Created, error) {
	c, err := s.Client(ctx, p.UserID)
	if err != nil {
		return Created{}, err
	}
	n.ProjectKey = strings.ToUpper(strings.TrimSpace(n.ProjectKey))
	n.Summary = strings.TrimSpace(n.Summary)
	n.Description = strings.TrimSpace(n.Description)

	meta, err := c.createMeta(ctx, n.ProjectKey, n.IssueTypeID)
	if err != nil {
		return Created{}, err
	}
	var missing []string
	for _, f := range meta {
		if f.Required && !f.HasDefaultValue && !knownFields[f.FieldID] {
			missing = append(missing, cmp.Or(f.Name, f.FieldID))
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return Created{}, &MissingFieldsError{Fields: missing, CreateURL: c.createURL(ctx, n)}
	}
	onScreen := map[string]bool{}
	for _, f := range meta {
		onScreen[f.FieldID] = true
	}

	fields := map[string]any{
		"project":   map[string]string{"key": n.ProjectKey},
		"issuetype": map[string]string{"id": n.IssueTypeID},
		"summary":   n.Summary,
	}
	if n.Description != "" && onScreen["description"] {
		fields["description"] = adf(n.Description)
	}
	// Com o campo na tela, a atribuição vai junto; sem ele, vai depois, numa
	// chamada própria (o Jira recusaria um campo fora da tela).
	assignNow := n.AssignToMe && onScreen["assignee"] && c.accountID != ""
	if assignNow {
		fields["assignee"] = map[string]string{"accountId": c.accountID}
	}

	var created struct {
		ID  string `json:"id"`
		Key string `json:"key"`
	}
	if err := c.Do(ctx, http.MethodPost, "/rest/api/3/issue", nil, map[string]any{"fields": fields}, &created); err != nil {
		return Created{}, rejected(err)
	}
	s.logger.InfoContext(ctx, "issue criada no Jira", "user_id", p.UserID, "key", created.Key)

	res := Created{Assigned: assignNow}
	if n.AssignToMe && !assignNow && c.accountID != "" {
		err := c.Do(ctx, http.MethodPut, "/rest/api/3/issue/"+url.PathEscape(created.Key)+"/assignee", nil,
			map[string]string{"accountId": c.accountID}, nil)
		if err != nil {
			s.logger.WarnContext(ctx, "atribuir a issue criada", "key", created.Key, "err", err)
		}
		res.Assigned = err == nil
	}

	// Lê a issue de volta para ter status, tipo e nome do projeto como o Jira
	// gravou. Se a leitura falhar, a issue existe do mesmo jeito: usa o que já
	// se sabe, e a próxima busca do seletor corrige a cópia local.
	is, err := c.GetIssue(ctx, created.Key)
	if err != nil {
		s.logger.WarnContext(ctx, "ler a issue criada", "key", created.Key, "err", err)
		project, _, _ := strings.Cut(created.Key, "-")
		is = Issue{
			ID: created.ID, Key: created.Key, Summary: n.Summary, ProjectKey: project, ProjectName: project,
			StatusCategory: "new", URL: issueURL(c.siteURL, created.Key),
			Updated: time.Unix(0, 0).UTC(),
		}
	}
	if err := s.cache(ctx, p, []Issue{is}); err != nil {
		return Created{}, err
	}
	res.Issue = is
	return res, nil
}

// metaField é um campo da tela de criação.
type metaField struct {
	FieldID         string `json:"fieldId"`
	Name            string `json:"name"`
	Required        bool   `json:"required"`
	HasDefaultValue bool   `json:"hasDefaultValue"`
}

type createMeta []metaField

// createMeta lê os campos da tela de criação do tipo no projeto
// (GET /rest/api/3/issue/createmeta/{projeto}/issuetypes/{tipo}).
func (c *Client) createMeta(ctx context.Context, projectKey, issueTypeID string) (createMeta, error) {
	var fields createMeta
	for startAt := 0; ; {
		var page struct {
			// A documentação da Atlassian chama a lista de "fields"; algumas
			// versões responderam "values". Lê as duas.
			Fields     []metaField `json:"fields"`
			Values     []metaField `json:"values"`
			Total      int         `json:"total"`
			MaxResults int         `json:"maxResults"`
		}
		err := c.Do(ctx, http.MethodGet,
			"/rest/api/3/issue/createmeta/"+url.PathEscape(projectKey)+"/issuetypes/"+url.PathEscape(issueTypeID),
			url.Values{"startAt": {strconv.Itoa(startAt)}, "maxResults": {"200"}}, nil, &page)
		var apiErr *APIError
		if errors.As(err, &apiErr) && (apiErr.StatusCode == http.StatusNotFound || apiErr.StatusCode == http.StatusBadRequest || apiErr.StatusCode == http.StatusForbidden) {
			return nil, ErrProjectNotFound
		}
		if err != nil {
			return nil, err
		}
		got := append(page.Fields, page.Values...)
		fields = append(fields, got...)
		startAt += len(got)
		if len(got) == 0 || startAt >= page.Total || startAt > 2000 {
			return fields, nil
		}
	}
}

// createURL monta o link da tela de criação do Jira com projeto, tipo e resumo
// preenchidos. O projeto vai pelo id, que a tela exige; sem conseguir lê-lo,
// abre a tela de criação sem projeto.
func (c *Client) createURL(ctx context.Context, n NewIssue) string {
	q := url.Values{"issuetype": {n.IssueTypeID}, "summary": {n.Summary}}
	var pr struct {
		ID string `json:"id"`
	}
	if err := c.Do(ctx, http.MethodGet, "/rest/api/3/project/"+url.PathEscape(n.ProjectKey), nil, nil, &pr); err == nil && pr.ID != "" {
		q.Set("pid", pr.ID)
	}
	return strings.TrimRight(c.siteURL, "/") + "/secure/CreateIssueDetails!init.jspa?" + q.Encode()
}

// rejected traduz a recusa do Jira na criação: 400 e 403 viram
// *RejectedError com as mensagens dele; o resto passa como veio.
func rejected(err error) error {
	var apiErr *APIError
	if errors.As(err, &apiErr) && (apiErr.StatusCode == http.StatusBadRequest || apiErr.StatusCode == http.StatusForbidden) {
		msgs := apiErr.Messages
		if len(msgs) == 0 {
			msgs = []string{fmt.Sprintf("o Jira respondeu %d", apiErr.StatusCode)}
		}
		sort.Strings(msgs)
		return &RejectedError{Messages: msgs}
	}
	return err
}

// adf converte texto simples no formato de documento do Jira (Atlassian
// Document Format): cada linha não vazia vira um parágrafo.
func adf(text string) map[string]any {
	var content []any
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if line = strings.TrimRight(line, " \t"); line == "" {
			continue
		}
		content = append(content, map[string]any{
			"type":    "paragraph",
			"content": []any{map[string]any{"type": "text", "text": line}},
		})
	}
	return map[string]any{"type": "doc", "version": 1, "content": content}
}
