package outlook

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/jackc/pgx/v5"

	"github.com/alveshm/timetrack/backend/internal/db"
)

// maxWebhookBody limita o corpo de uma notificação (o Graph manda lotes pequenos).
const maxWebhookBody = 1 << 20

// notification é uma notificação de mudança (ou de ciclo de vida) do Graph.
type notification struct {
	SubscriptionID string `json:"subscriptionId"`
	ClientState    string `json:"clientState"`
	ChangeType     string `json:"changeType"`
	// LifecycleEvent vem nas notificações de ciclo de vida:
	// reauthorizationRequired, subscriptionRemoved ou missed.
	LifecycleEvent string `json:"lifecycleEvent"`
}

// handleWebhook recebe as notificações do Graph (POST /api/v1/webhooks/msgraph).
//
// Ao criar ou renovar uma assinatura, o Graph manda ?validationToken= e espera
// o mesmo texto de volta em até 10 segundos. Nas notificações, o clientState
// tem de bater com o segredo da assinatura; só então a leitura da agenda da
// pessoa fica pedida. A resposta é 202 logo em seguida: quem chama o Graph é o
// worker, nunca esta rota.
func (s *Service) handleWebhook(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.Enabled {
		http.NotFound(w, r)
		return
	}
	if token := r.URL.Query().Get("validationToken"); token != "" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, token)
		return
	}
	var body struct {
		Value []notification `json:"value"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxWebhookBody)).Decode(&body); err != nil {
		http.Error(w, "corpo inválido", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	for _, n := range body.Value {
		if n.SubscriptionID == "" {
			continue
		}
		sub := n.SubscriptionID
		cal, err := s.q.GetOutlookCalendarBySubscription(ctx, &sub)
		if errors.Is(err, pgx.ErrNoRows) {
			// Assinatura de uma conexão apagada: vence sozinha.
			s.logger.DebugContext(ctx, "notificação de assinatura desconhecida", "subscription_id", sub)
			continue
		}
		if err != nil {
			s.logger.ErrorContext(ctx, "falha ao ler a assinatura do graph", "err", err)
			http.Error(w, "erro interno", http.StatusInternalServerError)
			return
		}
		if cal.SubscriptionClientState == nil ||
			subtle.ConstantTimeCompare([]byte(n.ClientState), []byte(*cal.SubscriptionClientState)) != 1 {
			s.logger.WarnContext(ctx, "notificação do graph com clientState errado", "subscription_id", sub)
			continue
		}
		renew := n.LifecycleEvent == "reauthorizationRequired" || n.LifecycleEvent == "subscriptionRemoved"
		if err := s.q.RequestOutlookSyncBySubscription(ctx, db.RequestOutlookSyncBySubscriptionParams{
			Renew:          renew,
			SubscriptionID: &sub,
		}); err != nil {
			s.logger.ErrorContext(ctx, "falha ao pedir a leitura da agenda", "err", err)
			http.Error(w, "erro interno", http.StatusInternalServerError)
			return
		}
	}
	w.WriteHeader(http.StatusAccepted)
}
