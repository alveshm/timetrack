package api_test

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/alveshm/timetrack/backend/internal/api"
	"github.com/alveshm/timetrack/backend/internal/queue"
)

func (r response) timer() api.TimerState {
	r.t.Helper()
	var s api.TimerState
	r.decode(&s)
	return s
}

func (p *person) timer() api.TimerState {
	p.app.t.Helper()
	return p.do(http.MethodGet, "/timer", nil, nil).want(http.StatusOK).timer()
}

func (p *person) play(body any) api.TimerState {
	p.app.t.Helper()
	return p.do(http.MethodPost, "/timer/start", body, nil).want(http.StatusOK).timer()
}

func (p *person) entries() []api.TimeEntry {
	p.app.t.Helper()
	var list api.TimeEntryList
	p.do(http.MethodGet, week(), nil, nil).want(http.StatusOK).decode(&list)
	return list.Items
}

func wantStatus(t *testing.T, s api.TimerState, status api.TimerStatus, issue string, accumulated int64) {
	t.Helper()
	key := ""
	if s.JiraIssue != nil {
		key = s.JiraIssue.Key
	}
	if s.Status != status || key != issue || s.AccumulatedSec != accumulated {
		t.Fatalf("timer %s/%q/%ds, esperava %s/%q/%ds: %s", s.Status, key, s.AccumulatedSec, status, issue, accumulated, mustJSON(s))
	}
}

func TestTimerPlayPauseSwitchStop(t *testing.T) {
	a := newApp(t)
	ana := a.login("ana@empresa.com")
	s := a.seed(ana.me.Organization.Id)
	a.clock.Set(at(9, 0))

	wantStatus(t, ana.timer(), api.Idle, "", 0)

	// Play: abre um trecho agora.
	st := ana.play(map[string]any{"jiraIssueKey": "proj-1", "description": "revisão"})
	wantStatus(t, st, api.Running, s.issueKey, 0)
	if st.Entry == nil || !st.Entry.StartedAt.Equal(at(9, 0)) || st.Entry.EndedAt != nil || st.Entry.Source != api.Timer ||
		st.Description != "revisão" || !st.SessionStartedAt.Equal(at(9, 0)) || !st.ServerTime.Equal(at(9, 0)) {
		t.Fatalf("play: %s", mustJSON(st))
	}
	first := st.Entry.Id
	if list := ana.entries(); len(list) != 1 || list[0].EndedAt != nil {
		t.Fatalf("o trecho aberto aparece no calendário: %s", mustJSON(list))
	}

	// Play de novo na mesma issue (outra aba, clique duplo) não muda nada.
	a.clock.Advance(10 * time.Minute)
	if st := ana.play(map[string]any{"jiraIssueKey": s.issueKey}); st.Entry.Id != first {
		t.Fatalf("play repetido abriu outro trecho: %s", mustJSON(st))
	}

	// Pause: fecha o trecho como lançamento normal e a issue fica na barra.
	a.clock.Advance(20 * time.Minute)
	st = ana.do(http.MethodPost, "/timer/pause", nil, nil).want(http.StatusOK).timer()
	wantStatus(t, st, api.Paused, s.issueKey, 30*60)
	if st.Entry != nil || st.Description != "revisão" || st.DiscardedShortSegment != nil {
		t.Fatalf("pause: %s", mustJSON(st))
	}
	if e := ana.do(http.MethodGet, "/time-entries/"+first.String(), nil, nil).want(http.StatusOK).entry(); e.EndedAt == nil ||
		!e.EndedAt.Equal(at(9, 30)) || *e.DurationMin != 30 || e.Description != "revisão" {
		t.Fatalf("trecho depois do pause: %+v", e)
	}
	// Pause sem nada rodando não muda nada.
	wantStatus(t, ana.do(http.MethodPost, "/timer/pause", nil, nil).want(http.StatusOK).timer(), api.Paused, s.issueKey, 30*60)

	// Retomar (play sem issue) abre outro trecho na mesma sessão.
	a.clock.Advance(10 * time.Minute)
	st = ana.play(map[string]any{})
	wantStatus(t, st, api.Running, s.issueKey, 30*60)
	if !st.Entry.StartedAt.Equal(at(9, 40)) || !st.SessionStartedAt.Equal(at(9, 0)) || st.Description != "revisão" {
		t.Fatalf("retomar: %s", mustJSON(st))
	}

	// Play em outra issue pausa a atual e começa uma sessão nova.
	a.clock.Advance(20 * time.Minute)
	st = ana.play(map[string]any{"jiraIssueKey": s.otherIssueKey})
	wantStatus(t, st, api.Running, s.otherIssueKey, 0)
	if !st.Entry.StartedAt.Equal(at(10, 0)) || !st.SessionStartedAt.Equal(at(10, 0)) || st.Description != "" {
		t.Fatalf("troca de issue: %s", mustJSON(st))
	}

	// Trecho com menos de 1 minuto é descartado.
	a.clock.Advance(45 * time.Second)
	st = ana.do(http.MethodPost, "/timer/pause", nil, nil).want(http.StatusOK).timer()
	wantStatus(t, st, api.Paused, s.otherIssueKey, 0)
	if st.DiscardedShortSegment == nil || !*st.DiscardedShortSegment {
		t.Fatalf("trecho curto não foi descartado: %s", mustJSON(st))
	}

	// Atividade interna também tem timer; parar limpa a barra.
	a.clock.Advance(time.Minute)
	st = ana.play(map[string]any{"activityId": s.activity})
	if st.Status != api.Running || st.Activity == nil || st.Activity.Name != "Treinamento" || st.JiraIssue != nil {
		t.Fatalf("timer em atividade: %s", mustJSON(st))
	}
	a.clock.Advance(15 * time.Minute)
	wantStatus(t, ana.do(http.MethodPost, "/timer/stop", nil, nil).want(http.StatusOK).timer(), api.Idle, "", 0)
	wantStatus(t, ana.timer(), api.Idle, "", 0)
	// Parar de novo não faz mal.
	wantStatus(t, ana.do(http.MethodPost, "/timer/stop", nil, nil).want(http.StatusOK).timer(), api.Idle, "", 0)

	// No calendário: 9:00-9:30 e 9:40-10:00 em PROJ-1 e 10:01:45-10:16:45 na atividade.
	list := ana.entries()
	if len(list) != 3 || *list[0].DurationMin != 30 || *list[1].DurationMin != 20 || *list[2].DurationMin != 15 ||
		list[2].Activity == nil {
		t.Fatalf("lançamentos do timer: %s", mustJSON(list))
	}
	for _, e := range list {
		if e.Source != api.Timer || e.EndedAt == nil {
			t.Fatalf("trecho errado: %+v", e)
		}
	}

	// Depois de parar, um play começa uma sessão nova, do zero.
	ana.play(map[string]any{"jiraIssueKey": s.issueKey})
	a.clock.Advance(5 * time.Minute)
	ana.do(http.MethodPost, "/timer/pause", nil, nil).want(http.StatusOK)
	if st := ana.timer(); st.AccumulatedSec != 5*60 {
		t.Fatalf("sessão nova depois de parar: %s", mustJSON(st))
	}
}

func TestTimerValidation(t *testing.T) {
	a := newApp(t)
	ana := a.login("ana@empresa.com")
	s := a.seed(ana.me.Organization.Id)
	a.clock.Set(at(10, 0))

	ana.do(http.MethodPost, "/timer/start", nil, nil).want(http.StatusBadRequest)
	ana.do(http.MethodPost, "/timer/start", map[string]any{}, nil).wantError(http.StatusConflict, "nothing_to_resume")
	ana.do(http.MethodPost, "/timer/start", map[string]any{"jiraIssueKey": s.issueKey, "activityId": s.activity}, nil).
		wantError(http.StatusBadRequest, "invalid_request")
	ana.do(http.MethodPost, "/timer/start", map[string]any{"jiraIssueKey": "PROJ 1"}, nil).wantError(http.StatusBadRequest, "invalid_request")
	ana.do(http.MethodPost, "/timer/start", map[string]any{"jiraIssueKey": s.issueKey, "description": strings.Repeat("a", 2001)}, nil).
		want(http.StatusBadRequest)
	ana.do(http.MethodPost, "/timer/start", map[string]any{"jiraIssueKey": "NOPE-1"}, nil).wantError(http.StatusUnprocessableEntity, "jira_issue_unknown")
	ana.do(http.MethodPost, "/timer/start", map[string]any{"activityId": s.inactive}, nil).wantError(http.StatusUnprocessableEntity, "activity_inactive")

	// Um lançamento mais tarde no dia impede o timer de rodar agora.
	ana.do(http.MethodPost, "/time-entries", newEntry(s.issueKey, at(11, 0), at(12, 0)), nil).want(http.StatusCreated)
	ana.do(http.MethodPost, "/timer/start", map[string]any{"jiraIssueKey": s.issueKey}, nil).wantError(http.StatusConflict, "overlap")
	wantStatus(t, ana.timer(), api.Idle, "", 0)

	// Sem o token anti-CSRF, nada muda.
	csrf := ana.me.CsrfToken
	ana.me.CsrfToken = ""
	ana.do(http.MethodPost, "/timer/start", map[string]any{"jiraIssueKey": s.issueKey}, nil).wantError(http.StatusForbidden, "csrf")
	ana.me.CsrfToken = csrf

	// Sem sessão, 401.
	anon := &person{app: a, client: http.DefaultClient}
	anon.do(http.MethodGet, "/timer", nil, nil).want(http.StatusUnauthorized)
}

func TestTimerIsPerPerson(t *testing.T) {
	a := newApp(t)
	ana, bia := a.login("ana@empresa.com"), a.login("bia@empresa.com")
	s := a.seed(ana.me.Organization.Id)
	a.clock.Set(at(9, 0))

	ana.play(map[string]any{"jiraIssueKey": s.issueKey})
	wantStatus(t, bia.timer(), api.Idle, "", 0)
	// Bia pode rodar o dela na mesma issue ao mesmo tempo.
	bia.play(map[string]any{"jiraIssueKey": s.issueKey})
	a.clock.Advance(time.Hour)
	wantStatus(t, bia.do(http.MethodPost, "/timer/stop", nil, nil).want(http.StatusOK).timer(), api.Idle, "", 0)
	// Parar o de Bia não mexe no de Ana.
	if st := ana.timer(); st.Status != api.Running || len(ana.entries()) != 1 {
		t.Fatalf("timer de Ana depois de Bia parar: %s", mustJSON(st))
	}
}

// events abre GET /timer/events como a pessoa e devolve os estados que chegam.
func (p *person) events(t *testing.T) <-chan api.TimerState {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.app.srv.URL+"/api/v1/timer/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := p.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("GET /timer/events: %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	coverage.Lock()
	route, _, err := p.app.router.FindRoute(req)
	if err != nil {
		t.Fatalf("GET /timer/events fora do contrato: %v", err)
	}
	coverage.ops[route.Operation.OperationID+" 200"] = true
	coverage.tests[strings.SplitN(t.Name(), "/", 2)[0]] = true
	coverage.Unlock()

	out := make(chan api.TimerState, 16)
	go func() {
		defer close(out)
		defer res.Body.Close()
		sc := bufio.NewScanner(res.Body)
		var event string
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, "event: "):
				event = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: ") && event == "timer":
				var s api.TimerState
				if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &s); err == nil {
					out <- s
				}
			case line == "":
				event = ""
			}
		}
	}()
	t.Cleanup(cancel)
	return out
}

func next(t *testing.T, ch <-chan api.TimerState) api.TimerState {
	t.Helper()
	select {
	case s, ok := <-ch:
		if !ok {
			t.Fatal("o fluxo de eventos fechou")
		}
		return s
	case <-time.After(5 * time.Second):
		t.Fatal("nenhum evento em 5 s")
	}
	return api.TimerState{}
}

// nextWith espera um evento que satisfaça ok (eventos intermediários da mesma
// mudança podem chegar antes).
func nextWith(t *testing.T, ch <-chan api.TimerState, ok func(api.TimerState) bool) api.TimerState {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case s, open := <-ch:
			if !open {
				t.Fatal("o fluxo de eventos fechou")
			}
			if ok(s) {
				return s
			}
		case <-deadline:
			t.Fatal("o evento esperado não chegou em 5 s")
		}
	}
}

func TestTimerEventsReachEveryTab(t *testing.T) {
	a := newApp(t)
	ana, bia := a.login("ana@empresa.com"), a.login("bia@empresa.com")
	s := a.seed(ana.me.Organization.Id)
	a.clock.Set(at(9, 0))
	select {
	case <-a.hub.Ready():
	case <-time.After(5 * time.Second):
		t.Fatal("o hub do timer não começou a escutar")
	}

	// Duas abas de Ana e uma de Bia.
	tab1, tab2, biaTab := ana.events(t), ana.events(t), bia.events(t)
	for _, ch := range []<-chan api.TimerState{tab1, tab2, biaTab} {
		wantStatus(t, next(t, ch), api.Idle, "", 0)
	}

	// Play na primeira aba chega nas duas.
	ana.play(map[string]any{"jiraIssueKey": s.issueKey})
	for _, ch := range []<-chan api.TimerState{tab1, tab2} {
		nextWith(t, ch, func(st api.TimerState) bool { return st.Status == api.Running && st.JiraIssue.Key == s.issueKey })
	}

	// Troca de issue: pausa uma e roda a outra, e as abas veem o estado final.
	a.clock.Advance(10 * time.Minute)
	ana.play(map[string]any{"jiraIssueKey": s.otherIssueKey})
	for _, ch := range []<-chan api.TimerState{tab1, tab2} {
		nextWith(t, ch, func(st api.TimerState) bool { return st.Status == api.Running && st.JiraIssue.Key == s.otherIssueKey })
	}

	// Pause.
	a.clock.Advance(10 * time.Minute)
	ana.do(http.MethodPost, "/timer/pause", nil, nil).want(http.StatusOK)
	for _, ch := range []<-chan api.TimerState{tab1, tab2} {
		nextWith(t, ch, func(st api.TimerState) bool { return st.Status == api.Paused && st.AccumulatedSec == 600 })
	}

	// Trocar a issue do trecho rodando pelo calendário também avisa.
	st := ana.play(map[string]any{})
	ana.do(http.MethodPatch, "/time-entries/"+st.Entry.Id.String(), map[string]any{"jiraIssueKey": s.issueKey},
		map[string]string{"If-Match": `"1"`}).want(http.StatusOK)
	nextWith(t, tab1, func(st api.TimerState) bool { return st.Status == api.Running && st.JiraIssue.Key == s.issueKey })

	// Nada disso chegou para Bia.
	select {
	case st := <-biaTab:
		t.Fatalf("Bia recebeu evento do timer de Ana: %s", mustJSON(st))
	case <-time.After(200 * time.Millisecond):
	}
}

func TestForgottenTimer(t *testing.T) {
	a := newApp(t)
	ana := a.login("ana@empresa.com") // fuso padrão: America/Sao_Paulo (UTC-3)
	s := a.seed(ana.me.Organization.Id)
	<-a.hub.Ready()
	ctx := context.Background()

	// Play às 17:00 em São Paulo (20:00 UTC).
	a.clock.Set(at(20, 0))
	ana.play(map[string]any{"jiraIssueKey": s.issueKey})
	tab := ana.events(t)
	next(t, tab)

	watch := func(now time.Time) {
		t.Helper()
		w := &queue.WatchTimersWorker{DB: a.pool, ForgottenAfter: 4 * time.Hour, Now: func() time.Time { return now }}
		if err := w.Work(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}

	// 3 h depois, nada.
	watch(at(23, 0))
	if st := ana.timer(); st.ForgottenAt != nil {
		t.Fatalf("aviso antes do limite: %s", mustJSON(st))
	}
	// 5 h depois (22:00 em São Paulo): aviso, uma vez só, e a aba fica sabendo.
	watch(at(20, 0).Add(5 * time.Hour))
	st := nextWith(t, tab, func(st api.TimerState) bool { return st.ForgottenAt != nil })
	if st.Status != api.Running {
		t.Fatalf("aviso de timer esquecido: %s", mustJSON(st))
	}
	firstNotice := *st.ForgottenAt
	watch(at(20, 0).Add(6 * time.Hour))
	if st := ana.timer(); !st.ForgottenAt.Equal(firstNotice) {
		t.Fatalf("aviso repetido: %s", mustJSON(st))
	}

	// Passou da meia-noite em São Paulo (03:00 UTC do dia 2): o trecho fecha na
	// meia-noite e o timer fica pausado para revisar.
	watch(at(20, 0).Add(7*time.Hour + 30*time.Minute))
	st = nextWith(t, tab, func(st api.TimerState) bool { return st.Status == api.Paused })
	if st.AutoPausedAt == nil || st.JiraIssue.Key != s.issueKey || st.AccumulatedSec != 7*3600 {
		t.Fatalf("timer fechado no fim do dia: %s", mustJSON(st))
	}
	list := ana.entries()
	if len(list) != 1 || !list[0].EndedAt.Equal(at(20, 0).Add(7*time.Hour)) {
		t.Fatalf("trecho fechado na meia-noite: %s", mustJSON(list))
	}

	// Play de novo limpa os avisos.
	a.clock.Set(at(20, 0).Add(12 * time.Hour))
	if st := ana.play(map[string]any{}); st.AutoPausedAt != nil || st.ForgottenAt != nil {
		t.Fatalf("avisos depois do play: %s", mustJSON(st))
	}
}
