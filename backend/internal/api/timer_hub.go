package api

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// TimerChannel é o canal do Postgres em que o gatilho notify_timer_changed
// avisa (com o id da pessoa) que um timer mudou.
const TimerChannel = "timer_changed"

// TimerHub escuta o canal timer_changed numa conexão própria do Postgres e
// acorda as conexões de GET /timer/events da pessoa afetada. Como o aviso vem
// do banco, mudanças feitas por outra réplica da API ou pelo worker também
// chegam.
//
// Rode Run numa goroutine; quando o contexto dele termina, os fluxos abertos
// são encerrados (o navegador reconecta em outra réplica).
type TimerHub struct {
	connConfig *pgx.ConnConfig
	logger     *slog.Logger

	// PingInterval é o intervalo do comentário que mantém o fluxo vivo em
	// proxies que fecham conexões caladas.
	PingInterval time.Duration
	// MaxStream é quanto um fluxo dura antes de a API fechá-lo. O navegador
	// reconecta, e a sessão é conferida de novo.
	MaxStream time.Duration

	mu    sync.Mutex
	subs  map[uuid.UUID]map[chan struct{}]struct{}
	ready chan struct{}
	once  sync.Once
	done  chan struct{}
}

// NewTimerHub cria o hub. connConfig é a configuração de conexão do pool
// (pool.Config().ConnConfig); o hub abre uma conexão só para o LISTEN.
func NewTimerHub(connConfig *pgx.ConnConfig, logger *slog.Logger) *TimerHub {
	if logger == nil {
		logger = slog.Default()
	}
	return &TimerHub{
		connConfig:   connConfig.Copy(),
		logger:       logger,
		PingInterval: 25 * time.Second,
		MaxStream:    10 * time.Minute,
		subs:         map[uuid.UUID]map[chan struct{}]struct{}{},
		ready:        make(chan struct{}),
		done:         make(chan struct{}),
	}
}

// Ready fecha quando o primeiro LISTEN está ativo.
func (h *TimerHub) Ready() <-chan struct{} { return h.ready }

// Done fecha quando Run termina.
func (h *TimerHub) Done() <-chan struct{} { return h.done }

// Subscribe devolve um canal que recebe um sinal sempre que o timer da pessoa
// muda (sinais seguidos se juntam num só). Chame cancel ao sair.
func (h *TimerHub) Subscribe(userID uuid.UUID) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	h.mu.Lock()
	if h.subs[userID] == nil {
		h.subs[userID] = map[chan struct{}]struct{}{}
	}
	h.subs[userID][ch] = struct{}{}
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		delete(h.subs[userID], ch)
		if len(h.subs[userID]) == 0 {
			delete(h.subs, userID)
		}
		h.mu.Unlock()
	}
}

func (h *TimerHub) signal(userID uuid.UUID) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs[userID] {
		poke(ch)
	}
}

// signalAll acorda todo mundo: depois de reconectar ao banco, avisos podem ter
// se perdido.
func (h *TimerHub) signalAll() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, set := range h.subs {
		for ch := range set {
			poke(ch)
		}
	}
}

func poke(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// Run escuta o canal até ctx terminar, reconectando com espera crescente se a
// conexão cair.
func (h *TimerHub) Run(ctx context.Context) {
	defer close(h.done)
	backoff := time.Second
	for first := true; ctx.Err() == nil; first = false {
		err := h.listen(ctx, !first)
		if ctx.Err() != nil {
			return
		}
		h.logger.WarnContext(ctx, "escuta do timer caiu; reconectando", "err", err, "in", backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

func (h *TimerHub) listen(ctx context.Context, reconnect bool) error {
	conn, err := pgx.ConnectConfig(ctx, h.connConfig)
	if err != nil {
		return err
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = conn.Close(closeCtx)
	}()
	if _, err := conn.Exec(ctx, "LISTEN "+TimerChannel); err != nil {
		return err
	}
	h.once.Do(func() { close(h.ready) })
	if reconnect {
		h.signalAll()
	}
	for {
		n, err := conn.WaitForNotification(ctx)
		if err != nil {
			return err
		}
		if id, err := uuid.Parse(n.Payload); err == nil {
			h.signal(id)
		}
	}
}
