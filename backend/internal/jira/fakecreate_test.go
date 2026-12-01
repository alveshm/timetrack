package jira_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

// fakeProject é um projeto do site falso onde se cria issues.
type fakeProject struct {
	id, key, name string
	types         []fakeType
	// creators são as contas que podem criar issues; assigners, as que podem
	// atribuir issues (a si mesmas).
	creators, assigners []string
}

// fakeType é um tipo de issue do projeto e os campos da tela de criação.
type fakeType struct {
	id, name string
	subtask  bool
	// fields: id do campo -> obrigatório sem valor padrão. Sem "description"
	// ou "assignee" aqui, o campo não está na tela.
	fields map[string]bool
}

// standardFields é a tela de criação comum: resumo obrigatório, descrição e
// responsável opcionais.
func standardFields() map[string]bool {
	return map[string]bool{"project": true, "issuetype": true, "summary": true, "reporter": false, "description": false, "assignee": false}
}

func (f *fakeAtlassian) addProject(pr *fakeProject) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.projects == nil {
		f.projects = map[string]*fakeProject{}
	}
	f.projects[pr.key] = pr
}

func (pr *fakeProject) typeByID(id string) *fakeType {
	for i := range pr.types {
		if pr.types[i].id == id {
			return &pr.types[i]
		}
	}
	return nil
}

func (f *fakeAtlassian) lastCreated() map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.created) == 0 {
		return nil
	}
	return f.created[len(f.created)-1]
}

func (f *fakeAtlassian) issueByKey(key string) *fakeIssue {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, is := range f.issues {
		if is.key == key {
			return is
		}
	}
	return nil
}

func (f *fakeAtlassian) createRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /ex/jira/{cloud}/rest/api/3/project/search", f.withToken(func(w http.ResponseWriter, r *http.Request, account string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		q := r.URL.Query()
		if q.Get("action") != "create" || q.Get("expand") != "issueTypes" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"errorMessages": []string{"faltou action=create e expand=issueTypes"}})
			return
		}
		var keys []string
		for k := range f.projects {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		values := []map[string]any{}
		for _, k := range keys {
			pr := f.projects[k]
			text := strings.ToLower(q.Get("query"))
			if !slices.Contains(pr.creators, account) ||
				(text != "" && !strings.Contains(strings.ToLower(pr.name), text) && !strings.Contains(strings.ToLower(pr.key), text)) {
				continue
			}
			types := []map[string]any{}
			for _, t := range pr.types {
				types = append(types, map[string]any{"id": t.id, "name": t.name, "subtask": t.subtask})
			}
			values = append(values, map[string]any{"id": pr.id, "key": pr.key, "name": pr.name, "issueTypes": types})
		}
		writeJSON(w, http.StatusOK, map[string]any{"values": values, "isLast": true})
	}))

	mux.HandleFunc("GET /ex/jira/{cloud}/rest/api/3/project/{key}", f.withToken(func(w http.ResponseWriter, r *http.Request, account string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		pr := f.projects[r.PathValue("key")]
		if pr == nil || !slices.Contains(pr.creators, account) {
			writeJSON(w, http.StatusNotFound, map[string]any{"errorMessages": []string{"No project could be found"}})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"id": pr.id, "key": pr.key, "name": pr.name})
	}))

	mux.HandleFunc("GET /ex/jira/{cloud}/rest/api/3/issue/createmeta/{project}/issuetypes/{type}", f.withToken(func(w http.ResponseWriter, r *http.Request, account string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		pr := f.projects[r.PathValue("project")]
		if pr == nil || !slices.Contains(pr.creators, account) || pr.typeByID(r.PathValue("type")) == nil {
			writeJSON(w, http.StatusNotFound, map[string]any{"errorMessages": []string{"Issue type not found"}})
			return
		}
		t := pr.typeByID(r.PathValue("type"))
		ids := make([]string, 0, len(t.fields))
		for id := range t.fields {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		// Uma página de 2 campos de cada vez, para exercitar a paginação.
		start, _ := strconv.Atoi(r.URL.Query().Get("startAt"))
		end := min(start+2, len(ids))
		fields := []map[string]any{}
		for _, id := range ids[min(start, len(ids)):end] {
			fields = append(fields, map[string]any{
				"fieldId": id, "key": id, "name": "Campo " + id,
				"required": t.fields[id], "hasDefaultValue": id == "reporter",
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{"fields": fields, "startAt": start, "maxResults": 2, "total": len(ids)})
	}))

	mux.HandleFunc("POST /ex/jira/{cloud}/rest/api/3/issue", f.withToken(func(w http.ResponseWriter, r *http.Request, account string) {
		var body struct {
			Fields map[string]json.RawMessage `json:"fields"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"errorMessages": []string{"corpo inválido"}})
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		var raw map[string]any
		b, _ := json.Marshal(body.Fields)
		_ = json.Unmarshal(b, &raw)
		f.created = append(f.created, raw)

		var project, issueType struct {
			Key string `json:"key"`
			ID  string `json:"id"`
		}
		_ = json.Unmarshal(body.Fields["project"], &project)
		_ = json.Unmarshal(body.Fields["issuetype"], &issueType)
		pr := f.projects[project.Key]
		if pr == nil || !slices.Contains(pr.creators, account) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"errors": map[string]string{"project": "Você não tem permissão para criar issues neste projeto."}})
			return
		}
		t := pr.typeByID(issueType.ID)
		if t == nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"errors": map[string]string{"issuetype": "Especifique um tipo de issue válido."}})
			return
		}
		errs := map[string]string{}
		for id := range body.Fields {
			if _, ok := t.fields[id]; !ok {
				errs[id] = fmt.Sprintf("Field '%s' cannot be set. It is not on the appropriate screen, or unknown.", id)
			}
		}
		for id, required := range t.fields {
			if _, ok := body.Fields[id]; required && !ok {
				errs[id] = "Campo obrigatório."
			}
		}
		var summary string
		_ = json.Unmarshal(body.Fields["summary"], &summary)
		if strings.TrimSpace(summary) == "" {
			errs["summary"] = "Você deve especificar um resumo."
		}
		var assignee struct {
			AccountID string `json:"accountId"`
		}
		if a, ok := body.Fields["assignee"]; ok {
			_ = json.Unmarshal(a, &assignee)
			if !slices.Contains(pr.assigners, account) {
				errs["assignee"] = "Você não tem permissão para atribuir issues."
			}
		}
		if len(errs) > 0 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"errorMessages": []string{}, "errors": errs})
			return
		}
		n := 1
		for _, is := range f.issues {
			if is.project == pr.key {
				n++
			}
		}
		is := &fakeIssue{
			id: strconv.Itoa(20000 + len(f.issues)), key: fmt.Sprintf("%s-%d", pr.key, n), summary: summary,
			project: pr.key, status: "A fazer", category: "new", assignee: assignee.AccountID,
			updated: "2026-12-01T10:00:00.000-0300", issueType: t.name,
		}
		f.issues = append(f.issues, is)
		writeJSON(w, http.StatusCreated, map[string]any{"id": is.id, "key": is.key, "self": "https://api.atlassian.com/rest/api/3/issue/" + is.id})
	}))

	mux.HandleFunc("PUT /ex/jira/{cloud}/rest/api/3/issue/{key}/assignee", f.withToken(func(w http.ResponseWriter, r *http.Request, account string) {
		var body struct {
			AccountID string `json:"accountId"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, is := range f.issues {
			if is.key != r.PathValue("key") {
				continue
			}
			if pr := f.projects[is.project]; pr == nil || !slices.Contains(pr.assigners, account) {
				writeJSON(w, http.StatusForbidden, map[string]any{"errorMessages": []string{"Você não tem permissão para atribuir issues."}})
				return
			}
			is.assignee = body.AccountID
			w.WriteHeader(http.StatusNoContent)
			return
		}
		writeJSON(w, http.StatusNotFound, map[string]any{"errorMessages": []string{"Issue não existe"}})
	}))
}
