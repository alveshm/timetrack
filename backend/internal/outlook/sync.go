package outlook

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alveshm/timetrack/backend/internal/db"
)

const (
	// maxDeltaPages limita as páginas de uma leitura (100 eventos cada).
	maxDeltaPages = 100
	// windowSlack é quanto a janela pode envelhecer antes de uma leitura
	// completa com a janela nova (o delta só acompanha a janela original).
	windowSlack = 7 * 24 * time.Hour
	// subscriptionLifetime é a validade pedida para a assinatura. O máximo do
	// Graph para eventos do Outlook é 4230 minutos (menos de 3 dias).
	subscriptionLifetime = 4200 * time.Minute
	// renewBefore renova a assinatura quando falta menos que isso para vencer.
	renewBefore = 24 * time.Hour
	maxSubject  = 500
)

// SyncResult resume uma leitura da agenda.
type SyncResult struct {
	// Skipped: a pessoa desconectou ou precisa conectar de novo.
	Skipped bool
	Full    bool
	Upserts int
	Removed int
}

// graphTime é o dateTimeTimeZone do Graph.
type graphTime struct {
	DateTime string `json:"dateTime"`
	TimeZone string `json:"timeZone"`
}

func (t graphTime) parse() (time.Time, error) {
	loc := time.UTC
	if tz := t.TimeZone; tz != "" && !strings.EqualFold(tz, "UTC") {
		l, err := time.LoadLocation(tz)
		if err != nil {
			return time.Time{}, fmt.Errorf("fuso %q: %w", tz, err)
		}
		loc = l
	}
	return time.ParseInLocation("2006-01-02T15:04:05.999999999", t.DateTime, loc)
}

// graphEvent é um evento devolvido por /me/calendarView/delta.
type graphEvent struct {
	ID      string `json:"id"`
	Removed *struct {
		Reason string `json:"reason"`
	} `json:"@removed"`
	Subject     string    `json:"subject"`
	Type        string    `json:"type"`
	IsAllDay    bool      `json:"isAllDay"`
	IsCancelled bool      `json:"isCancelled"`
	ShowAs      string    `json:"showAs"`
	Start       graphTime `json:"start"`
	End         graphTime `json:"end"`
	WebLink     string    `json:"webLink"`
	Location    struct {
		DisplayName string `json:"displayName"`
	} `json:"location"`
	Organizer struct {
		EmailAddress struct {
			Name    string `json:"name"`
			Address string `json:"address"`
		} `json:"emailAddress"`
	} `json:"organizer"`
	ResponseStatus struct {
		Response string `json:"response"`
	} `json:"responseStatus"`
}

type deltaPage struct {
	Value     []graphEvent `json:"value"`
	NextLink  string       `json:"@odata.nextLink"`
	DeltaLink string       `json:"@odata.deltaLink"`
}

// meeting diz se o evento vira sugestão: reuniões com horário, não canceladas,
// não recusadas e que ocupam a agenda. Evento de dia inteiro (feriado,
// férias) e "livre" (lembretes) ficam de fora.
func (e graphEvent) meeting() bool {
	return e.Removed == nil && !e.IsCancelled && !e.IsAllDay && e.Type != "seriesMaster" &&
		!strings.EqualFold(e.ShowAs, "free") && !strings.EqualFold(e.ResponseStatus.Response, "declined")
}

// SyncUser lê as mudanças da agenda da pessoa e atualiza as sugestões. A
// primeira leitura (ou quando a janela envelheceu) é completa e apaga o que o
// calendário não tem mais; as seguintes seguem o deltaLink. Depois da leitura,
// cria ou renova a assinatura do webhook.
func (s *Service) SyncUser(ctx context.Context, userID uuid.UUID) (SyncResult, error) {
	if !s.cfg.Enabled {
		return SyncResult{Skipped: true}, nil
	}
	cal, err := s.q.GetOutlookCalendar(ctx, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return SyncResult{Skipped: true}, nil
	}
	if err != nil {
		return SyncResult{}, err
	}
	conn, err := s.q.GetIntegrationConnection(ctx, db.GetIntegrationConnectionParams{UserID: userID, Provider: Provider})
	if errors.Is(err, pgx.ErrNoRows) {
		return SyncResult{Skipped: true}, nil
	}
	if err != nil {
		return SyncResult{}, err
	}
	cl, err := s.client(ctx, userID)
	if errors.Is(err, ErrNeedsReauth) || errors.Is(err, ErrNotConnected) {
		return SyncResult{Skipped: true}, nil
	}
	if err != nil {
		return SyncResult{}, s.syncFailed(ctx, userID, err)
	}

	res, err := s.readDelta(ctx, cl, cal, conn.OrganizationID)
	var ge *GraphError
	if errors.As(err, &ge) && !res.Full && (ge.StatusCode == http.StatusGone || ge.Code == "SyncStateNotFound" ||
		ge.Code == "SyncStateInvalid" || ge.Code == "ResyncRequired") {
		// O Graph esqueceu o delta (passou tempo demais): leitura completa.
		s.logger.InfoContext(ctx, "delta do outlook expirou; lendo a agenda inteira", "user_id", userID)
		cal.DeltaLink = nil
		res, err = s.readDelta(ctx, cl, cal, conn.OrganizationID)
	}
	if errors.Is(err, ErrNeedsReauth) {
		return SyncResult{Skipped: true}, nil
	}
	if err != nil {
		return res, s.syncFailed(ctx, userID, err)
	}

	if err := s.ensureSubscription(ctx, cl, userID); err != nil {
		// Sem webhook as sugestões ainda chegam pela leitura periódica.
		s.logger.WarnContext(ctx, "não deu para assinar o webhook do graph", "user_id", userID, "err", err)
	}
	return res, nil
}

func (s *Service) syncFailed(ctx context.Context, userID uuid.UUID, cause error) error {
	now := s.now()
	msg := cause.Error()
	if utf8.RuneCountInString(msg) > 500 {
		msg = string([]rune(msg)[:500])
	}
	if err := s.q.SaveOutlookSyncError(ctx, db.SaveOutlookSyncErrorParams{LastError: msg, SyncedAt: &now, UserID: userID}); err != nil {
		return errors.Join(cause, err)
	}
	return cause
}

// readDelta percorre as páginas do delta e grava cada evento. Só no fim grava
// o deltaLink novo: se cair no meio, a próxima leitura refaz do link antigo
// (as gravações são idempotentes).
func (s *Service) readDelta(ctx context.Context, cl *graphClient, cal db.OutlookCalendar, orgID uuid.UUID) (SyncResult, error) {
	now := s.now()
	res := SyncResult{}
	freshStart := startOfDay(now.AddDate(0, 0, -s.cfg.PastDays))
	var winStart, winEnd time.Time
	var next string
	if cal.DeltaLink == nil || cal.WindowStart == nil || cal.WindowEnd == nil || cal.WindowStart.Before(freshStart.Add(-windowSlack)) {
		res.Full = true
		winStart, winEnd = freshStart, startOfDay(now.AddDate(0, 0, s.cfg.FutureDays+1))
		next = "/me/calendarView/delta?" + url.Values{
			"startDateTime": {winStart.Format(time.RFC3339)},
			"endDateTime":   {winEnd.Format(time.RFC3339)},
		}.Encode()
	} else {
		winStart, winEnd, next = *cal.WindowStart, *cal.WindowEnd, *cal.DeltaLink
	}

	seen := []string{}
	var deltaLink string
	for page := 0; next != ""; page++ {
		if page >= maxDeltaPages {
			return res, fmt.Errorf("graph: delta com mais de %d páginas", maxDeltaPages)
		}
		var p deltaPage
		// UTC nos horários e páginas de 100 eventos.
		if err := cl.do(ctx, http.MethodGet, next, nil, &p,
			"Prefer", `outlook.timezone="UTC", odata.maxpagesize=100`); err != nil {
			return res, err
		}
		for _, ev := range p.Value {
			if ev.ID == "" {
				continue
			}
			kept, err := s.apply(ctx, cal.UserID, orgID, ev)
			if err != nil {
				return res, err
			}
			if kept {
				res.Upserts++
				seen = append(seen, ev.ID)
			} else {
				res.Removed++
			}
		}
		next, deltaLink = p.NextLink, p.DeltaLink
	}
	if deltaLink == "" {
		return res, errors.New("graph: delta terminou sem @odata.deltaLink")
	}
	if res.Full {
		n, err := s.q.DeleteCalendarSuggestionsNotIn(ctx, db.DeleteCalendarSuggestionsNotInParams{UserID: cal.UserID, Keep: seen})
		if err != nil {
			return res, err
		}
		res.Removed += int(n)
	}
	if err := s.q.SaveOutlookSyncResult(ctx, db.SaveOutlookSyncResultParams{
		DeltaLink:   &deltaLink,
		WindowStart: &winStart,
		WindowEnd:   &winEnd,
		SyncedAt:    &now,
		UserID:      cal.UserID,
	}); err != nil {
		return res, err
	}
	return res, nil
}

// apply grava ou apaga a sugestão do evento. Devolve true quando ela ficou.
func (s *Service) apply(ctx context.Context, userID, orgID uuid.UUID, ev graphEvent) (bool, error) {
	if ev.meeting() {
		start, err1 := ev.Start.parse()
		end, err2 := ev.End.parse()
		if err := errors.Join(err1, err2); err != nil {
			s.logger.WarnContext(ctx, "evento do outlook com horário inválido", "user_id", userID, "err", err)
		} else if end.After(start) {
			organizer := ev.Organizer.EmailAddress.Name
			if organizer == "" {
				organizer = ev.Organizer.EmailAddress.Address
			}
			return true, s.q.UpsertCalendarSuggestion(ctx, db.UpsertCalendarSuggestionParams{
				OrganizationID: orgID,
				UserID:         userID,
				ExternalID:     ev.ID,
				Subject:        truncate(strings.TrimSpace(ev.Subject), maxSubject),
				StartsAt:       start.UTC(),
				EndsAt:         end.UTC(),
				Location:       truncate(ev.Location.DisplayName, maxSubject),
				Organizer:      truncate(organizer, maxSubject),
				WebLink:        safeLink(ev.WebLink),
			})
		}
	}
	return false, s.q.DeleteCalendarSuggestion(ctx, db.DeleteCalendarSuggestionParams{UserID: userID, ExternalID: ev.ID})
}

// ensureSubscription cria ou renova a assinatura de webhook em /me/events.
// Sem WebhookURL (PUBLIC_URL em http) não faz nada.
func (s *Service) ensureSubscription(ctx context.Context, cl *graphClient, userID uuid.UUID) error {
	if s.cfg.WebhookURL == "" {
		return nil
	}
	cal, err := s.q.GetOutlookCalendar(ctx, userID)
	if err != nil {
		return err
	}
	now := s.now()
	if cal.SubscriptionID != nil && cal.SubscriptionExpiresAt != nil && cal.SubscriptionExpiresAt.After(now.Add(renewBefore)) {
		return nil
	}
	expires := now.Add(subscriptionLifetime).UTC().Truncate(time.Second)
	var sub struct {
		ID                 string    `json:"id"`
		ExpirationDateTime time.Time `json:"expirationDateTime"`
	}
	if cal.SubscriptionID != nil && cal.SubscriptionClientState != nil {
		err := cl.do(ctx, http.MethodPatch, "/subscriptions/"+url.PathEscape(*cal.SubscriptionID),
			map[string]any{"expirationDateTime": expires}, &sub)
		if err == nil {
			return s.saveSubscription(ctx, userID, *cal.SubscriptionID, *cal.SubscriptionClientState, sub.ExpirationDateTime, expires)
		}
		if !isStatus(err, http.StatusNotFound) {
			return err
		}
		// A assinatura sumiu (venceu ou o Graph removeu): cria outra.
	}
	state, err := randomString()
	if err != nil {
		return err
	}
	if err := cl.do(ctx, http.MethodPost, "/subscriptions", map[string]any{
		"changeType":               "created,updated,deleted",
		"notificationUrl":          s.cfg.WebhookURL,
		"lifecycleNotificationUrl": s.cfg.WebhookURL,
		"resource":                 "me/events",
		"expirationDateTime":       expires,
		"clientState":              state,
	}, &sub); err != nil {
		return err
	}
	if sub.ID == "" {
		return errors.New("graph: assinatura criada sem id")
	}
	return s.saveSubscription(ctx, userID, sub.ID, state, sub.ExpirationDateTime, expires)
}

func (s *Service) saveSubscription(ctx context.Context, userID uuid.UUID, id, state string, got, asked time.Time) error {
	if got.IsZero() {
		got = asked
	}
	return s.q.SaveOutlookSubscription(ctx, db.SaveOutlookSubscriptionParams{
		SubscriptionID:          &id,
		SubscriptionClientState: &state,
		SubscriptionExpiresAt:   &got,
		UserID:                  userID,
	})
}

func startOfDay(t time.Time) time.Time {
	y, m, d := t.UTC().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// safeLink guarda o link do evento só quando é https (a tela abre o link).
func safeLink(s string) string {
	if u, err := url.Parse(s); err == nil && u.Scheme == "https" && u.Host != "" {
		return s
	}
	return ""
}
