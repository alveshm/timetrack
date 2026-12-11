package jira_test

import (
	"cmp"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// fakeIssue é uma issue do site falso. hiddenFrom são as contas sem acesso.
type fakeIssue struct {
	id, key, summary, project, status, category, assignee, parent string
	hiddenFrom                                                    []string
	updated                                                       string
	issueType                                                     string
	subtask                                                       bool
}

func (i *fakeIssue) json() map[string]any {
	fields := map[string]any{
		"summary":   i.summary,
		"project":   map[string]any{"key": i.project, "name": "Projeto " + i.project},
		"issuetype": map[string]any{"name": cmp.Or(i.issueType, "Tarefa"), "subtask": i.subtask},
		"status":    map[string]any{"name": i.status, "statusCategory": map[string]any{"key": i.category}},
		"updated":   i.updated,
	}
	if i.parent != "" {
		fields["parent"] = map[string]any{"key": i.parent}
	}
	return map[string]any{"id": i.id, "key": i.key, "fields": fields}
}

// addIssue cria uma issue no site falso. category: new, indeterminate ou done.
func (f *fakeAtlassian) addIssue(key, summary, category, assignee string, hiddenFrom ...string) *fakeIssue {
	f.mu.Lock()
	defer f.mu.Unlock()
	project, _, _ := strings.Cut(key, "-")
	is := &fakeIssue{
		id: strconv.Itoa(10000 + len(f.issues)), key: key, summary: summary, project: project,
		status:   map[string]string{"new": "A fazer", "indeterminate": "Em andamento", "done": "Concluída"}[category],
		category: category, assignee: assignee, hiddenFrom: hiddenFrom,
		updated: fmt.Sprintf("2026-11-%02dT10:00:00.000-0300", 1+len(f.issues)),
	}
	f.issues = append(f.issues, is)
	return is
}

// view marca a issue como aberta pela conta (vai para o topo do histórico).
func (f *fakeAtlassian) view(account, key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.viewed == nil {
		f.viewed = map[string][]string{}
	}
	f.viewed[account] = append([]string{key}, slices.DeleteFunc(f.viewed[account], func(k string) bool { return k == key })...)
}

// grant cria tokens válidos para a conta, sem passar pelo consentimento.
func (f *fakeAtlassian) grant(account string) (access, refresh string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq++
	access, refresh = fmt.Sprintf("at-%d", f.seq), fmt.Sprintf("rt-%d", f.seq)
	f.access[access] = account
	f.refresh[refresh] = account
	return access, refresh
}

func (f *fakeAtlassian) lastJQL() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.jqls) == 0 {
		return ""
	}
	return f.jqls[len(f.jqls)-1]
}

func (f *fakeAtlassian) visible(is *fakeIssue, account string) bool {
	return !slices.Contains(is.hiddenFrom, account)
}

var summaryClause = regexp.MustCompile(`summary ~ "([^"*]+)\*"`)

func (f *fakeAtlassian) issueRoutes(mux *http.ServeMux) {
	failing := func() bool {
		if f.jiraErr > 0 {
			f.jiraErr--
			return true
		}
		return false
	}
	mux.HandleFunc("GET /ex/jira/{cloud}/rest/api/3/issue/{key}", f.withToken(func(w http.ResponseWriter, r *http.Request, account string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if failing() {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"errorMessages": []string{"falhou"}})
			return
		}
		f.gets[r.PathValue("key")]++
		for _, is := range f.issues {
			if (is.key == r.PathValue("key") || is.id == r.PathValue("key")) && f.visible(is, account) {
				writeJSON(w, http.StatusOK, is.json())
				return
			}
		}
		writeJSON(w, http.StatusNotFound, map[string]any{"errorMessages": []string{"Issue does not exist or you do not have permission to see it."}})
	}))
	mux.HandleFunc("GET /ex/jira/{cloud}/rest/api/3/search/jql", f.withToken(func(w http.ResponseWriter, r *http.Request, account string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		jql := r.URL.Query().Get("jql")
		f.jqls = append(f.jqls, jql)
		if failing() {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"errorMessages": []string{"falhou"}})
			return
		}
		if r.URL.Query().Get("fields") == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"errorMessages": []string{"sem fields"}})
			return
		}
		max, _ := strconv.Atoi(r.URL.Query().Get("maxResults"))
		var found []*fakeIssue
		switch {
		case strings.Contains(jql, "issueHistory()"):
			for _, k := range f.viewed[account] {
				for _, is := range f.issues {
					if is.key == k && f.visible(is, account) {
						found = append(found, is)
					}
				}
			}
		case strings.HasPrefix(jql, "assignee = currentUser() AND statusCategory != Done"):
			for i := len(f.issues) - 1; i >= 0; i-- { // mais atualizadas primeiro
				is := f.issues[i]
				if is.assignee == account && is.category != "done" && f.visible(is, account) {
					found = append(found, is)
				}
			}
		default:
			words := summaryClause.FindAllStringSubmatch(jql, -1)
			if len(words) == 0 || strings.Count(jql, `"`) != 2*len(words) {
				writeJSON(w, http.StatusBadRequest, map[string]any{"errorMessages": []string{"JQL inesperada: " + jql}})
				return
			}
		next:
			for _, is := range f.issues {
				if !f.visible(is, account) {
					continue
				}
				for _, m := range words {
					if !hasWordPrefix(is.summary, m[1]) {
						continue next
					}
				}
				found = append(found, is)
			}
		}
		if max > 0 && len(found) > max {
			found = found[:max]
		}
		out := make([]map[string]any, 0, len(found))
		for _, is := range found {
			out = append(out, is.json())
		}
		writeJSON(w, http.StatusOK, map[string]any{"issues": out, "isLast": true})
	}))
}

func hasWordPrefix(text, prefix string) bool {
	for _, w := range strings.Fields(strings.ToLower(text)) {
		if strings.HasPrefix(w, strings.ToLower(prefix)) {
			return true
		}
	}
	return false
}
