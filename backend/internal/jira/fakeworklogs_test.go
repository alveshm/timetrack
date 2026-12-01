package jira_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"time"
)

// fakeWorklog é um worklog do site falso.
type fakeWorklog struct {
	id, issueID, author string
	started             time.Time
	seconds             int
	comment             string
	entryID             string
}

func (w *fakeWorklog) json(withProps bool) map[string]any {
	out := map[string]any{
		"id": w.id, "issueId": w.issueID, "author": map[string]any{"accountId": w.author},
		"started": w.started.Format("2006-01-02T15:04:05.000-0700"), "timeSpentSeconds": w.seconds,
	}
	if withProps && w.entryID != "" {
		out["properties"] = []map[string]any{{"key": "timetrack", "value": map[string]any{"entryId": w.entryID}}}
	}
	return out
}

type worklogBody struct {
	Started          string `json:"started"`
	TimeSpentSeconds int    `json:"timeSpentSeconds"`
	Comment          struct {
		Type    string `json:"type"`
		Content []struct {
			Type    string `json:"type"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"content"`
	} `json:"comment"`
	Properties []struct {
		Key   string `json:"key"`
		Value struct {
			EntryID string `json:"entryId"`
		} `json:"value"`
	} `json:"properties"`
}

func (b worklogBody) text() string {
	var s string
	for _, p := range b.Comment.Content {
		for _, t := range p.Content {
			s += t.Text
		}
	}
	return s
}

// worklogsOf devolve os worklogs de uma issue (pelo id), em ordem de criação.
func (f *fakeAtlassian) worklogsOf(issueID string) []fakeWorklog {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []fakeWorklog
	for _, w := range f.worklogs {
		if w.issueID == issueID {
			out = append(out, *w)
		}
	}
	return out
}

// removeWorklog apaga um worklog direto no Jira (alguém apagou à mão).
func (f *fakeAtlassian) removeWorklog(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.worklogs = slices.DeleteFunc(f.worklogs, func(w *fakeWorklog) bool { return w.id == id })
}

func (f *fakeAtlassian) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.wlCalls)
}

func (f *fakeAtlassian) worklogRoutes(mux *http.ServeMux) {
	// issue acha a issue visível para a conta; nil responde 404.
	issue := func(w http.ResponseWriter, r *http.Request, account string) *fakeIssue {
		for _, is := range f.issues {
			if (is.id == r.PathValue("issue") || is.key == r.PathValue("issue")) && f.visible(is, account) {
				return is
			}
		}
		writeJSON(w, http.StatusNotFound, map[string]any{"errorMessages": []string{"Issue does not exist or you do not have permission to see it."}})
		return nil
	}
	// start registra a chamada e diz se ela deve falhar com 500.
	start := func(w http.ResponseWriter, r *http.Request) bool {
		if hook := f.onWorklog; hook != nil {
			hook(r.Method)
		}
		f.mu.Lock()
		f.wlCalls = append(f.wlCalls, r.Method+" "+r.PathValue("issue")+"/"+r.PathValue("id"))
		if f.wlErr > 0 {
			f.wlErr--
			f.mu.Unlock()
			writeJSON(w, http.StatusInternalServerError, map[string]any{"errorMessages": []string{"falhou"}})
			return false
		}
		f.mu.Unlock()
		if r.Method != http.MethodGet && r.URL.Query().Get("notifyUsers") != "false" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"errorMessages": []string{"esperava notifyUsers=false"}})
			return false
		}
		return true
	}
	parse := func(w http.ResponseWriter, r *http.Request) (worklogBody, time.Time, bool) {
		var b worklogBody
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"errorMessages": []string{"corpo inválido"}})
			return b, time.Time{}, false
		}
		started, err := time.Parse("2006-01-02T15:04:05.000-0700", b.Started)
		if err != nil || b.TimeSpentSeconds < 60 || b.Comment.Type != "doc" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"errors": map[string]string{"started": "worklog inválido: " + b.Started}})
			return b, time.Time{}, false
		}
		return b, started, true
	}

	mux.HandleFunc("POST /ex/jira/{cloud}/rest/api/3/issue/{issue}/worklog", f.withToken(func(w http.ResponseWriter, r *http.Request, account string) {
		if !start(w, r) {
			return
		}
		b, started, ok := parse(w, r)
		if !ok {
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		is := issue(w, r, account)
		if is == nil {
			return
		}
		if slices.Contains(f.noWorklogFor, account) {
			writeJSON(w, http.StatusForbidden, map[string]any{"errorMessages": []string{"You do not have the permission to associate a worklog to this issue."}})
			return
		}
		f.wlSeq++
		wl := &fakeWorklog{id: strconv.Itoa(20000 + f.wlSeq), issueID: is.id, author: account, started: started, seconds: b.TimeSpentSeconds, comment: b.text()}
		for _, p := range b.Properties {
			if p.Key == "timetrack" {
				wl.entryID = p.Value.EntryID
			}
		}
		f.worklogs = append(f.worklogs, wl)
		if f.loseCreate > 0 {
			f.loseCreate--
			writeJSON(w, http.StatusInternalServerError, map[string]any{"errorMessages": []string{"resposta perdida"}})
			return
		}
		writeJSON(w, http.StatusCreated, wl.json(false))
	}))
	mux.HandleFunc("GET /ex/jira/{cloud}/rest/api/3/issue/{issue}/worklog", f.withToken(func(w http.ResponseWriter, r *http.Request, account string) {
		if !start(w, r) {
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		is := issue(w, r, account)
		if is == nil {
			return
		}
		var list []map[string]any
		for _, wl := range f.worklogs {
			if wl.issueID == is.id {
				list = append(list, wl.json(r.URL.Query().Get("expand") == "properties"))
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"startAt": 0, "maxResults": 1000, "total": len(list), "worklogs": list})
	}))
	byID := func(w http.ResponseWriter, r *http.Request, account string) *fakeWorklog {
		is := issue(w, r, account)
		if is == nil {
			return nil
		}
		for _, wl := range f.worklogs {
			if wl.id == r.PathValue("id") && wl.issueID == is.id {
				if wl.author != account {
					writeJSON(w, http.StatusForbidden, map[string]any{"errorMessages": []string{"só o autor muda o worklog"}})
					return nil
				}
				return wl
			}
		}
		writeJSON(w, http.StatusNotFound, map[string]any{"errorMessages": []string{"Cannot find worklog with id: " + r.PathValue("id")}})
		return nil
	}
	mux.HandleFunc("PUT /ex/jira/{cloud}/rest/api/3/issue/{issue}/worklog/{id}", f.withToken(func(w http.ResponseWriter, r *http.Request, account string) {
		if !start(w, r) {
			return
		}
		b, started, ok := parse(w, r)
		if !ok {
			return
		}
		if len(b.Properties) > 0 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"errorMessages": []string{"propriedades só na criação"}})
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		wl := byID(w, r, account)
		if wl == nil {
			return
		}
		wl.started, wl.seconds, wl.comment = started, b.TimeSpentSeconds, b.text()
		writeJSON(w, http.StatusOK, wl.json(false))
	}))
	mux.HandleFunc("DELETE /ex/jira/{cloud}/rest/api/3/issue/{issue}/worklog/{id}", f.withToken(func(w http.ResponseWriter, r *http.Request, account string) {
		if !start(w, r) {
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		wl := byID(w, r, account)
		if wl == nil {
			return
		}
		f.worklogs = slices.DeleteFunc(f.worklogs, func(x *fakeWorklog) bool { return x == wl })
		w.WriteHeader(http.StatusNoContent)
	}))
}
