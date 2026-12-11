package api_test

import (
	"context"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alveshm/timetrack/backend/internal/api"
	"github.com/alveshm/timetrack/backend/internal/auth"
	"github.com/alveshm/timetrack/backend/internal/outlook"
)

// suggest grava uma sugestão aberta da pessoa, como o worker faria.
func (a *app) suggest(p *person, externalID, subject string, start, end time.Time) {
	a.t.Helper()
	if _, err := a.pool.Exec(context.Background(), `
		INSERT INTO calendar_suggestions (organization_id, user_id, external_id, subject, starts_at, ends_at, web_link)
		VALUES ($1, $2, $3, $4, $5, $6, 'https://outlook.office365.com/owa/?itemid=' || $3)`,
		p.me.Organization.Id, p.me.Id, externalID, subject, start, end); err != nil {
		a.t.Fatal(err)
	}
}

func suggestionsPath(from, to time.Time) string {
	return "/calendar-suggestions?" + url.Values{"from": {from.Format(time.RFC3339)}, "to": {to.Format(time.RFC3339)}}.Encode()
}

func (p *person) suggestions() []api.CalendarSuggestion {
	var list api.CalendarSuggestionList
	p.do(http.MethodGet, suggestionsPath(at(0, 0), at(0, 0).AddDate(0, 0, 7)), nil, nil).want(http.StatusOK).decode(&list)
	return list.Items
}

func TestCalendarSuggestions(t *testing.T) {
	a := newApp(t)
	ana := a.login("ana@empresa.com")
	bia := a.login("bia@empresa.com")
	s := a.seed(ana.me.Organization.Id)

	a.suggest(ana, "ev-2", "Planejamento", at(14, 0), at(15, 0))
	a.suggest(ana, "ev-1", "Daily", at(9, 0), at(9, 15))
	a.suggest(ana, "ev-old", "Semana passada", at(9, 0).AddDate(0, 0, -7), at(10, 0).AddDate(0, 0, -7))
	a.suggest(bia, "ev-1", "Daily da Bia", at(9, 0), at(9, 15))

	got := ana.suggestions()
	if len(got) != 2 || got[0].Subject != "Daily" || got[1].Subject != "Planejamento" ||
		got[0].Status != api.SuggestionOpen || got[0].Source != api.SuggestionSourceOutlook || got[0].WebLink == nil {
		t.Fatalf("sugestões da ana: %+v", got)
	}
	daily, plan := got[0], got[1]

	ana.do(http.MethodGet, suggestionsPath(at(10, 0), at(9, 0)), nil, nil).wantError(http.StatusBadRequest, "bad_request")
	ana.do(http.MethodGet, suggestionsPath(at(0, 0), at(0, 0).AddDate(0, 0, 63)), nil, nil).wantError(http.StatusBadRequest, "bad_request")
	anon := &person{app: a, client: &http.Client{}}
	anon.do(http.MethodGet, suggestionsPath(at(0, 0), at(1, 0)), nil, nil).wantError(http.StatusUnauthorized, "unauthenticated")

	// Ignorar: some do calendário. A Bia não mexe nas sugestões da Ana.
	bia.do(http.MethodPost, "/calendar-suggestions/"+plan.Id.String()+"/dismiss", nil, nil).wantError(http.StatusNotFound, "not_found")
	var dismissed api.CalendarSuggestion
	ana.do(http.MethodPost, "/calendar-suggestions/"+plan.Id.String()+"/dismiss", nil, nil).want(http.StatusOK).decode(&dismissed)
	if dismissed.Status != api.SuggestionDismissed {
		t.Fatalf("dismiss: %+v", dismissed)
	}

	// Aceitar: o calendário cria o lançamento e liga a sugestão a ele.
	entry := ana.do(http.MethodPost, "/time-entries", map[string]any{
		"jiraIssueKey": s.issueKey, "startedAt": daily.StartsAt, "endedAt": daily.EndsAt, "description": daily.Subject,
	}, nil).want(http.StatusCreated).entry()
	biaEntry := bia.do(http.MethodPost, "/time-entries", newEntry(s.issueKey, at(16, 0), at(17, 0)), nil).want(http.StatusCreated).entry()

	accept := func(p *person, id uuid.UUID, entryID uuid.UUID) response {
		return p.do(http.MethodPost, "/calendar-suggestions/"+id.String()+"/accept", api.CalendarSuggestionAccept{TimeEntryId: entryID}, nil)
	}
	accept(ana, daily.Id, biaEntry.Id).wantError(http.StatusUnprocessableEntity, "time_entry_unknown")
	accept(ana, uuid.New(), entry.Id).wantError(http.StatusNotFound, "not_found")
	accept(bia, daily.Id, biaEntry.Id).wantError(http.StatusNotFound, "not_found")
	var accepted api.CalendarSuggestion
	accept(ana, daily.Id, entry.Id).want(http.StatusOK).decode(&accepted)
	if accepted.Status != api.SuggestionAccepted || accepted.TimeEntryId == nil || *accepted.TimeEntryId != entry.Id {
		t.Fatalf("accept: %+v", accepted)
	}

	if got := ana.suggestions(); len(got) != 0 {
		t.Fatalf("aceita e ignorada não aparecem: %+v", got)
	}
	if got := bia.suggestions(); len(got) != 1 || got[0].Subject != "Daily da Bia" {
		t.Fatalf("a bia continua com a dela: %+v", got)
	}
}

// fakeOutlook faz o papel do outlook.Service nos testes da API.
type fakeOutlook struct {
	status       outlook.Status
	syncErr      error
	syncs        int
	disconnected bool
}

func (f *fakeOutlook) Status(context.Context, uuid.UUID) (outlook.Status, error) {
	return f.status, nil
}

func (f *fakeOutlook) RequestSync(context.Context, uuid.UUID) error {
	f.syncs++
	return f.syncErr
}

func (f *fakeOutlook) Disconnect(context.Context, auth.Principal) error {
	f.disconnected = true
	return nil
}

func TestOutlookConnectionRoutes(t *testing.T) {
	// Sem Outlook configurado.
	a := newApp(t)
	ana := a.login("ana@empresa.com")
	var c api.OutlookConnection
	ana.do(http.MethodGet, "/integrations/outlook", nil, nil).want(http.StatusOK).decode(&c)
	if c.Status != api.OutlookNotConfigured || c.ConnectUrl != outlook.ConnectPath || c.Account != nil {
		t.Fatalf("não configurado: %+v", c)
	}
	ana.do(http.MethodPost, "/integrations/outlook/sync", nil, nil).wantError(http.StatusConflict, "outlook_not_configured")
	ana.do(http.MethodDelete, "/integrations/outlook", nil, nil).want(http.StatusNoContent)
	anon := &person{app: a, client: &http.Client{}}
	anon.do(http.MethodGet, "/integrations/outlook", nil, nil).want(http.StatusUnauthorized)
	anon.do(http.MethodPost, "/integrations/outlook/sync", nil, nil).want(http.StatusUnauthorized)
	anon.do(http.MethodDelete, "/integrations/outlook", nil, nil).want(http.StatusUnauthorized)

	// Conectado.
	synced := time.Now().Add(-time.Minute).UTC().Truncate(time.Second)
	fake := &fakeOutlook{status: outlook.Status{
		State: outlook.StateConnected, DisplayName: "Ana", Email: "ana@empresa.com",
		ConnectedAt: synced.Add(-time.Hour), LastSyncedAt: &synced, Notifications: true,
	}}
	b := newAppWith(t, api.WithOutlook(fake))
	bia := b.login("bia@empresa.com")
	bia.do(http.MethodGet, "/integrations/outlook", nil, nil).want(http.StatusOK).decode(&c)
	if c.Status != api.OutlookConnected || c.Account == nil || c.Account.Email != "ana@empresa.com" ||
		!c.Notifications || c.LastSyncedAt == nil || !c.LastSyncedAt.Equal(synced) {
		t.Fatalf("conectado: %+v", c)
	}
	bia.do(http.MethodPost, "/integrations/outlook/sync", nil, nil).want(http.StatusAccepted)
	for err, code := range map[error]string{
		outlook.ErrNotConnected: "outlook_not_connected",
		outlook.ErrNeedsReauth:  "outlook_needs_reauth",
	} {
		fake.syncErr = err
		bia.do(http.MethodPost, "/integrations/outlook/sync", nil, nil).wantError(http.StatusConflict, code)
	}
	bia.do(http.MethodDelete, "/integrations/outlook", nil, nil).want(http.StatusNoContent)
	if fake.syncs != 3 || !fake.disconnected {
		t.Fatalf("chamadas: %+v", fake)
	}
}
