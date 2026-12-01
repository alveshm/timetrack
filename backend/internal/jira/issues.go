package jira

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/alveshm/timetrack/backend/internal/auth"
	"github.com/alveshm/timetrack/backend/internal/db"
)

// Seletor de issues (M08): o que aparece quando a pessoa escolhe a issue de um
// bloco. Tudo sai do Jira com o token da pessoa, então ela só vê o que o Jira
// deixa ela ver; o que volta fica na cópia local (jira_issues), que os
// lançamentos usam para apontar para a issue sem chamar o Jira de novo.

// Formas como o texto da busca foi lido.
const (
	MatchLink = "link"
	MatchKey  = "key"
	MatchText = "text"
)

var (
	// ErrIssueNotFound: a issue não existe ou a pessoa não tem acesso a ela.
	ErrIssueNotFound = errors.New("jira: issue não encontrada")
	// ErrOtherSite: o link colado é de outro site Jira.
	ErrOtherSite = errors.New("jira: o link é de outro site Jira")
	// ErrLinkUnknown: o link é do site certo, mas não aponta para uma issue.
	ErrLinkUnknown = errors.New("jira: o link não aponta para uma issue")
)

// issueFields são os campos pedidos ao Jira em toda busca.
const issueFields = "summary,project,issuetype,status,parent,updated"

// keyPattern é uma chave de issue (PROJ-123), sem diferença de maiúsculas.
var keyPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*-[1-9][0-9]*$`)

// Issue é uma issue como o seletor mostra.
type Issue struct {
	ID             string
	Key            string
	Summary        string
	ProjectKey     string
	ProjectName    string
	IssueType      string
	StatusCategory string
	// Status é o nome do status no Jira. Vazio quando a issue veio só da
	// cópia local.
	Status    string
	ParentKey string
	// Subtask diz se o tipo é de subtarefa (o épico fica no avô).
	Subtask bool
	URL     string
	Updated time.Time
}

// PickerResult é o que o seletor recebe. Sem texto, Recent e Assigned; com
// texto, Results.
type PickerResult struct {
	Query    string
	Match    string
	Recent   []Issue
	Assigned []Issue
	Results  []Issue
}

// Picker monta o seletor de issues da pessoa. Com q vazio, traz as recentes
// (lançamentos dela aqui e, depois, as últimas que ela abriu no Jira) e as
// abertas atribuídas a ela. Com q, lê como link, chave ou texto.
//
// Erros: ErrNotConfigured, ErrNotConnected, ErrNeedsReauth, ErrOtherSite,
// ErrLinkUnknown, ou o erro do Jira.
func (s *Service) Picker(ctx context.Context, p auth.Principal, q string, limit int) (PickerResult, error) {
	if limit <= 0 {
		limit = 10
	}
	q = strings.TrimSpace(q)
	c, err := s.Client(ctx, p.UserID)
	if err != nil {
		return PickerResult{}, err
	}
	if q == "" {
		return s.suggestions(ctx, c, p, limit)
	}

	res := PickerResult{Query: q}
	switch {
	case strings.HasPrefix(strings.ToLower(q), "http://") || strings.HasPrefix(strings.ToLower(q), "https://"):
		res.Match = MatchLink
		key, err := keyFromLink(q, c.SiteURL())
		if err != nil {
			return PickerResult{}, err
		}
		res.Results, err = c.issueList(ctx, key)
		if err != nil {
			return PickerResult{}, err
		}
	case keyPattern.MatchString(q):
		res.Match = MatchKey
		res.Results, err = c.issueList(ctx, strings.ToUpper(q))
		if err != nil {
			return PickerResult{}, err
		}
	default:
		res.Match = MatchText
		jql := textJQL(q)
		if jql != "" {
			if res.Results, err = c.Search(ctx, jql, limit); err != nil {
				return PickerResult{}, err
			}
		}
	}
	if err := s.cache(ctx, p, res.Results); err != nil {
		return PickerResult{}, err
	}
	s.cacheAncestors(ctx, p, res.Results)
	return nonNil(res), nil
}

// suggestions é o seletor sem texto: recentes e atribuídas.
func (s *Service) suggestions(ctx context.Context, c *Client, p auth.Principal, limit int) (PickerResult, error) {
	// As duas buscas no Jira saem ao mesmo tempo, cada uma com o seu cliente
	// (o token é renovado com a linha travada, então isso é seguro).
	c2, err := s.Client(ctx, p.UserID)
	if err != nil {
		return PickerResult{}, err
	}
	type found struct {
		issues []Issue
		err    error
	}
	viewedCh, assignedCh := make(chan found, 1), make(chan found, 1)
	go func() {
		is, err := c.Search(ctx, "issuekey in issueHistory() ORDER BY lastViewed DESC", limit)
		viewedCh <- found{is, err}
	}()
	go func() {
		is, err := c2.Search(ctx, "assignee = currentUser() AND statusCategory != Done ORDER BY updated DESC", limit)
		assignedCh <- found{is, err}
	}()

	logged, err := s.q.ListRecentJiraIssuesForUser(ctx, db.ListRecentJiraIssuesForUserParams{
		UserID:         p.UserID,
		OrganizationID: p.OrganizationID,
		MaxResults:     int32(limit), //nolint:gosec // limit vem validado (1 a 50)
	})
	viewed, assigned := <-viewedCh, <-assignedCh
	if err != nil {
		return PickerResult{}, err
	}
	if viewed.err != nil {
		return PickerResult{}, viewed.err
	}
	if assigned.err != nil {
		return PickerResult{}, assigned.err
	}

	// Recentes: primeiro onde a pessoa lançou horas aqui, depois o que abriu no
	// Jira. A versão do Jira de uma issue é mais nova que a da cópia local.
	fresh := make(map[string]Issue, len(viewed.issues)+len(assigned.issues))
	for _, is := range append(append([]Issue{}, viewed.issues...), assigned.issues...) {
		fresh[is.ID] = is
	}
	seen := map[string]bool{}
	var recent []Issue
	for _, row := range logged {
		is, ok := fresh[row.JiraIssueID]
		if !ok {
			is = fromRow(row, c.SiteURL())
		}
		seen[is.ID] = true
		recent = append(recent, is)
	}
	for _, is := range viewed.issues {
		if len(recent) >= limit {
			break
		}
		if !seen[is.ID] {
			seen[is.ID] = true
			recent = append(recent, is)
		}
	}
	var mine []Issue
	for _, is := range assigned.issues {
		if !seen[is.ID] {
			mine = append(mine, is)
		}
	}

	if err := s.cache(ctx, p, append(append([]Issue{}, viewed.issues...), assigned.issues...)); err != nil {
		return PickerResult{}, err
	}
	s.cacheAncestors(ctx, p, append(append([]Issue{}, viewed.issues...), assigned.issues...))
	return nonNil(PickerResult{Recent: recent, Assigned: mine}), nil
}

// LookupIssue busca a issue pela chave no Jira, com a conta da pessoa, e
// atualiza a cópia local. Serve para quem recebe uma chave de fora do seletor
// (por exemplo, a API de lançamentos). Erros: ErrIssueNotFound e os de Client.
func (s *Service) LookupIssue(ctx context.Context, p auth.Principal, key string) (Issue, error) {
	key = strings.ToUpper(strings.TrimSpace(key))
	if !keyPattern.MatchString(key) {
		return Issue{}, ErrIssueNotFound
	}
	c, err := s.Client(ctx, p.UserID)
	if err != nil {
		return Issue{}, err
	}
	is, err := c.GetIssue(ctx, key)
	if err != nil {
		return Issue{}, err
	}
	if err := s.cache(ctx, p, []Issue{is}); err != nil {
		return Issue{}, err
	}
	s.cacheAncestors(ctx, p, []Issue{is})
	return is, nil
}

// cache grava as issues na cópia local da organização. Uma versão mais antiga
// não sobrescreve uma mais nova.
func (s *Service) cache(ctx context.Context, p auth.Principal, issues []Issue) error {
	for _, is := range issues {
		var parent *string
		if is.ParentKey != "" {
			pk := is.ParentKey
			parent = &pk
		}
		if _, err := s.q.UpsertJiraIssue(ctx, db.UpsertJiraIssueParams{
			OrganizationID: p.OrganizationID,
			JiraIssueID:    is.ID,
			Key:            is.Key,
			Summary:        is.Summary,
			ProjectKey:     is.ProjectKey,
			ProjectName:    is.ProjectName,
			IssueType:      is.IssueType,
			StatusCategory: is.StatusCategory,
			ParentKey:      parent,
			UpdatedAt:      is.Updated,
		}); err != nil {
			return fmt.Errorf("gravar a issue %s na cópia local: %w", is.Key, err)
		}
	}
	return nil
}

// maxAncestorFetches limita quantas issues-pai uma chamada do seletor busca.
const maxAncestorFetches = 20

// cacheAncestors grava na cópia local o pai de cada issue e, nas subtarefas,
// também o avô, para os relatórios (M10) acharem o épico com título sem chamar
// o Jira. Só busca o que falta na cópia, com até 4 chamadas ao mesmo tempo.
// Falhas só vão para o log: o seletor responde do mesmo jeito.
func (s *Service) cacheAncestors(ctx context.Context, p auth.Principal, issues []Issue) {
	// level: chave do pai -> também é preciso o pai dele (a filha é subtarefa).
	level := map[string]bool{}
	for _, is := range issues {
		if is.ParentKey != "" {
			level[is.ParentKey] = level[is.ParentKey] || is.Subtask
		}
	}
	done := map[string]bool{}
	fetched := 0
	for depth := 0; depth < 2 && len(level) > 0; depth++ {
		next := map[string]bool{}
		grandOf := map[string]bool{}
		var missing []string
		for key, grand := range level {
			if done[key] {
				continue
			}
			done[key] = true
			row, err := s.q.GetJiraIssueByKey(ctx, db.GetJiraIssueByKeyParams{OrganizationID: p.OrganizationID, Key: key})
			if err == nil {
				if grand && row.ParentKey != nil {
					next[*row.ParentKey] = false
				}
				continue
			}
			if fetched >= maxAncestorFetches {
				continue
			}
			fetched++
			missing = append(missing, key)
			grandOf[key] = grand
		}
		found := s.fetchIssues(ctx, p, missing)
		if err := s.cache(ctx, p, found); err != nil {
			s.logger.WarnContext(ctx, "gravar issues-pai na cópia local", "err", err)
			return
		}
		for _, is := range found {
			if grandOf[is.Key] && is.ParentKey != "" {
				next[is.ParentKey] = false
			}
		}
		level = next
	}
}

// fetchIssues lê as chaves no Jira, até 4 ao mesmo tempo, cada uma com o seu
// cliente. As que não existem ou falham ficam de fora (falhas vão para o log).
func (s *Service) fetchIssues(ctx context.Context, p auth.Principal, keys []string) []Issue {
	if len(keys) == 0 {
		return nil
	}
	type result struct {
		is  Issue
		err error
	}
	results := make(chan result, len(keys))
	sem := make(chan struct{}, 4)
	for _, key := range keys {
		go func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			c, err := s.Client(ctx, p.UserID)
			if err != nil {
				results <- result{err: err}
				return
			}
			is, err := c.GetIssue(ctx, key)
			results <- result{is, err}
		}()
	}
	var out []Issue
	for range keys {
		r := <-results
		switch {
		case r.err == nil:
			out = append(out, r.is)
		case !errors.Is(r.err, ErrIssueNotFound):
			s.logger.WarnContext(ctx, "buscar issue-pai no Jira", "err", r.err)
		}
	}
	return out
}

// Search roda uma JQL e devolve até max issues
// (GET /rest/api/3/search/jql).
func (c *Client) Search(ctx context.Context, jql string, maxResults int) ([]Issue, error) {
	var out struct {
		Issues []apiIssue `json:"issues"`
	}
	q := url.Values{
		"jql":        {jql},
		"fields":     {issueFields},
		"maxResults": {strconv.Itoa(maxResults)},
	}
	if err := c.Do(ctx, http.MethodGet, "/rest/api/3/search/jql", q, nil, &out); err != nil {
		return nil, err
	}
	issues := make([]Issue, 0, len(out.Issues))
	for _, ai := range out.Issues {
		issues = append(issues, ai.issue(c.siteURL))
	}
	return issues, nil
}

// GetIssue lê uma issue pela chave ou id. Devolve ErrIssueNotFound se ela não
// existe ou a pessoa não tem acesso.
func (c *Client) GetIssue(ctx context.Context, keyOrID string) (Issue, error) {
	var ai apiIssue
	err := c.Do(ctx, http.MethodGet, "/rest/api/3/issue/"+url.PathEscape(keyOrID), url.Values{"fields": {issueFields}}, nil, &ai)
	if IsNotFound(err) {
		return Issue{}, ErrIssueNotFound
	}
	if err != nil {
		return Issue{}, err
	}
	return ai.issue(c.siteURL), nil
}

// issueList é GetIssue como lista: vazia quando a issue não existe.
func (c *Client) issueList(ctx context.Context, key string) ([]Issue, error) {
	is, err := c.GetIssue(ctx, key)
	if errors.Is(err, ErrIssueNotFound) {
		return []Issue{}, nil
	}
	if err != nil {
		return nil, err
	}
	return []Issue{is}, nil
}

// apiIssue é uma issue como a API REST v3 devolve com issueFields.
type apiIssue struct {
	ID     string `json:"id"`
	Key    string `json:"key"`
	Fields struct {
		Summary string `json:"summary"`
		Project struct {
			Key  string `json:"key"`
			Name string `json:"name"`
		} `json:"project"`
		IssueType struct {
			Name    string `json:"name"`
			Subtask bool   `json:"subtask"`
		} `json:"issuetype"`
		Status struct {
			Name           string `json:"name"`
			StatusCategory struct {
				Key string `json:"key"`
			} `json:"statusCategory"`
		} `json:"status"`
		Parent *struct {
			Key string `json:"key"`
		} `json:"parent"`
		Updated string `json:"updated"`
	} `json:"fields"`
}

func (ai apiIssue) issue(siteURL string) Issue {
	f := ai.Fields
	is := Issue{
		ID:             ai.ID,
		Key:            ai.Key,
		Summary:        f.Summary,
		ProjectKey:     f.Project.Key,
		ProjectName:    f.Project.Name,
		IssueType:      f.IssueType.Name,
		Subtask:        f.IssueType.Subtask,
		StatusCategory: statusCategory(f.Status.StatusCategory.Key),
		Status:         f.Status.Name,
		URL:            issueURL(siteURL, ai.Key),
		Updated:        parseJiraTime(f.Updated),
	}
	if f.Parent != nil {
		is.ParentKey = f.Parent.Key
	}
	if is.ProjectKey == "" {
		is.ProjectKey, _, _ = strings.Cut(ai.Key, "-")
	}
	return is
}

func fromRow(r db.JiraIssue, siteURL string) Issue {
	is := Issue{
		ID:             r.JiraIssueID,
		Key:            r.Key,
		Summary:        r.Summary,
		ProjectKey:     r.ProjectKey,
		ProjectName:    r.ProjectName,
		IssueType:      r.IssueType,
		StatusCategory: r.StatusCategory,
		URL:            issueURL(siteURL, r.Key),
		Updated:        r.UpdatedAt,
	}
	if r.ParentKey != nil {
		is.ParentKey = *r.ParentKey
	}
	return is
}

// statusCategory traduz a categoria do Jira para o CHECK de jira_issues. A
// categoria "undefined" (sem categoria) conta como a fazer.
func statusCategory(k string) string {
	switch k {
	case "indeterminate", "done":
		return k
	default:
		return "new"
	}
}

// parseJiraTime lê datas como "2026-11-30T10:15:00.000-0300". Sem data, usa
// o zero: a próxima leitura com data sobrescreve a cópia.
func parseJiraTime(s string) time.Time {
	for _, layout := range []string{"2006-01-02T15:04:05.000-0700", time.RFC3339Nano} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Unix(0, 0).UTC()
}

func issueURL(siteURL, key string) string {
	return strings.TrimRight(siteURL, "/") + "/browse/" + key
}

// keyFromLink tira a chave de um link do site da pessoa: /browse/PROJ-1, ou
// ?selectedIssue=PROJ-1 (quadros e filtros).
func keyFromLink(raw, siteURL string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", ErrLinkUnknown
	}
	site, err := url.Parse(siteURL)
	if err != nil || !strings.EqualFold(u.Hostname(), site.Hostname()) {
		return "", ErrOtherSite
	}
	if k := u.Query().Get("selectedIssue"); keyPattern.MatchString(k) {
		return strings.ToUpper(k), nil
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	for i, part := range parts {
		if part == "browse" && i+1 < len(parts) && keyPattern.MatchString(parts[i+1]) {
			return strings.ToUpper(parts[i+1]), nil
		}
	}
	return "", ErrLinkUnknown
}

// textJQL busca as palavras no título, cada uma como prefixo. Só letras e
// números passam: os outros caracteres têm significado na JQL e na busca de
// texto do Jira. As palavras vão em minúsculas (a busca não diferencia) para
// AND, OR e NOT não virarem operadores. Devolve "" quando não sobra palavra.
func textJQL(q string) string {
	words := strings.FieldsFunc(strings.ToLower(q), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
	if len(words) == 0 {
		return ""
	}
	if len(words) > 8 {
		words = words[:8]
	}
	clauses := make([]string, len(words))
	for i, w := range words {
		clauses[i] = fmt.Sprintf(`summary ~ "%s*"`, w)
	}
	return strings.Join(clauses, " AND ") + " ORDER BY lastViewed DESC, updated DESC"
}

func nonNil(r PickerResult) PickerResult {
	if r.Recent == nil {
		r.Recent = []Issue{}
	}
	if r.Assigned == nil {
		r.Assigned = []Issue{}
	}
	if r.Results == nil {
		r.Results = []Issue{}
	}
	return r
}
