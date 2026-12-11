package outlook_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/alveshm/timetrack/backend/internal/queue"
	"github.com/alveshm/timetrack/backend/internal/testdb"
)

// O critério de pronto do M14: uma reunião nova aparece como sugestão em
// minutos. Aqui com o worker de verdade (River): a conexão pede a primeira
// leitura, o Graph avisa da reunião nova pelo webhook e o worker lê o delta.
func TestNewMeetingReachesTheCalendarThroughTheWorker(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	a := newApp(t, nil)
	ana := a.login("ana@empresa.com")
	start := time.Now().UTC().Truncate(time.Hour)
	a.fake.addAccount("ms-ana", "Ana", "ana@empresa.com")
	a.fake.put("ms-ana", event("a", "Daily", start, 30*time.Minute, nil))
	ana.connect("ms-ana", "Ana", "ana@empresa.com")

	worker, err := queue.NewWorkerClient(a.pool, queue.Config{
		Logger:                  testdb.Logger(),
		HeartbeatInterval:       time.Hour,
		Outlook:                 a.svc,
		OutlookDispatchInterval: 100 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := worker.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = worker.Stop(stopCtx)
	})

	waitFor := func(what string, ok func() bool) {
		t.Helper()
		for !ok() {
			select {
			case <-ctx.Done():
				t.Fatalf("esperando %s", what)
			case <-time.After(50 * time.Millisecond):
			}
		}
	}
	has := func(subject string) func() bool {
		return func() bool { return strings.Contains(strings.Join(subjects(ana.suggestions()), ","), subject) }
	}
	waitFor("a primeira leitura", has("Daily"))
	waitFor("a assinatura do webhook", func() bool { return a.fake.subscription("ms-ana") != nil })
	sub := a.fake.subscription("ms-ana")

	a.fake.put("ms-ana", event("b", "Reunião marcada agora", start.Add(2*time.Hour), time.Hour, nil))
	raw, _ := json.Marshal(map[string]any{"value": []any{map[string]any{
		"subscriptionId": sub.ID, "clientState": sub.ClientState, "changeType": "created",
	}}})
	res, err := http.Post(a.srv.URL+"/api/v1/webhooks/msgraph", "application/json", strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	notified := time.Now()
	waitFor("a reunião nova", has("Reunião marcada agora"))
	if d := time.Since(notified); d > 10*time.Second {
		t.Fatalf("a sugestão demorou %s", d)
	}
}
