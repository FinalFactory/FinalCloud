package discord

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"math/rand/v2"
	"net/url"
	"runtime"
	"time"

	"github.com/gorilla/websocket"
)

type session struct {
	token, id, resume, bot, user string
	seq                          *int64
	threads                      map[string]thread
}

func (s *session) reset() {
	s.id = ""
	s.resume = ""
	s.seq = nil
	s.bot = ""
	s.user = ""
	s.threads = nil
}
func (s *session) cache(t thread) {
	if s.threads == nil || len(s.threads) > 4096 {
		s.threads = map[string]thread{}
	}
	s.threads[t.ID] = t
}

type packet struct {
	Op       int             `json:"op"`
	Data     json.RawMessage `json:"d"`
	Type     string          `json:"t"`
	Sequence *int64          `json:"s"`
}

func (a *Adapter) Run(ctx context.Context) {
	for ctx.Err() == nil {
		run, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { defer close(done); a.connect(run) }()
		select {
		case <-ctx.Done():
		case <-a.reload:
		}
		cancel()
		<-done
	}
}
func (a *Adapter) connect(ctx context.Context) {
	cfg, e := a.Config.Credentials()
	if e != nil {
		a.set("invalid credentials", "")
		return
	}
	if !cfg.Discord.Enabled {
		a.set("disabled", "")
		return
	}
	if cfg.Discord.Token == "" {
		a.set("token required", "")
		return
	}
	s := &session{token: cfg.Discord.Token}
	delay := time.Second
	for ctx.Err() == nil {
		a.set("connecting", "")
		start := time.Now()
		err := a.gateway(ctx, s)
		if ctx.Err() != nil {
			return
		}
		if websocket.IsCloseError(err, 4004, 4010, 4011, 4012, 4013, 4014) {
			a.set("check token and intents", "")
			return
		}
		if websocket.IsCloseError(err, 4007, 4009) {
			s.reset()
		}
		a.set("reconnecting", "")
		if time.Since(start) > time.Minute {
			delay = time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay + rand.N(time.Second)):
		}
		delay = min(60*time.Second, delay*2)
	}
}
func (a *Adapter) gateway(ctx context.Context, s *session) error {
	endpoint := s.resume
	if endpoint == "" {
		var bot struct{ URL string }
		if e := a.rest(ctx, s.token, "GET", "/gateway/bot", nil, nil, &bot); e != nil {
			return e
		}
		endpoint = bot.URL
	}
	u, e := url.Parse(endpoint)
	if e != nil || a.base == apiURL && (u.Scheme != "wss" || u.User != nil) {
		return errors.New("invalid gateway")
	}
	u.RawQuery = "v=10&encoding=json"
	conn, _, e := websocket.DefaultDialer.DialContext(ctx, u.String(), nil)
	if e != nil {
		return e
	}
	defer conn.Close()
	conn.SetReadLimit(8 << 20)
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	var hello packet
	conn.SetReadDeadline(time.Now().Add(20 * time.Second))
	if e = conn.ReadJSON(&hello); e != nil {
		return e
	}
	var h struct {
		Interval int `json:"heartbeat_interval"`
	}
	if hello.Op != 10 || json.Unmarshal(hello.Data, &h) != nil || h.Interval <= 0 || h.Interval > 180000 {
		return errors.New("expected Hello")
	}
	conn.SetReadDeadline(time.Time{})
	interval := time.Duration(h.Interval) * time.Millisecond
	write := func(op int, data any) error {
		conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		return conn.WriteJSON(map[string]any{"op": op, "d": data})
	}
	if s.id != "" && s.seq != nil {
		e = write(6, map[string]any{"token": s.token, "session_id": s.id, "seq": s.seq})
	} else {
		e = write(2, map[string]any{"token": s.token, "intents": 1 | 1<<9 | 1<<12 | 1<<15, "properties": map[string]string{"os": runtime.GOOS, "browser": "FinalCloud", "device": "Desk"}})
	}
	if e != nil {
		return e
	}
	// Keep heartbeats independent of slow REST downloads, with one writer.
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	packets := make(chan packet, 64)
	fail := make(chan error, 1)
	go func() {
		defer close(packets)
		for {
			var p packet
			if err := conn.ReadJSON(&p); err != nil {
				fail <- err
				return
			}
			select {
			case packets <- p:
			case <-run.Done():
				fail <- run.Err()
				return
			}
		}
	}()
	events := make(chan packet, 128)
	workerDone := make(chan struct{})
	invalid := false
	// On a transient disconnect, finish queued events before resuming from the
	// last received sequence. Cancellation still interrupts downloads on reload.
	defer func() {
		close(events)
		<-workerDone
		if invalid {
			s.reset()
		}
	}()
	go func() {
		defer close(workerDone)
		for {
			select {
			case <-run.Done():
				return
			case p, ok := <-events:
				if !ok {
					return
				}
				if err := a.dispatch(run, s, p.Type, p.Data); err != nil && run.Err() == nil {
					log.Printf("Discord %s intake: %v", p.Type, err)
				}
			}
		}
	}()
	timer := time.NewTimer(rand.N(interval))
	defer timer.Stop()
	pending := false
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			if pending {
				return errors.New("missing heartbeat ack")
			}
			if e = write(1, s.seq); e != nil {
				return e
			}
			pending = true
			timer.Reset(interval)
		case p, ok := <-packets:
			if !ok {
				return <-fail
			}
			switch p.Op {
			case 1:
				if e = write(1, s.seq); e != nil {
					return e
				}
				pending = true
				timer.Reset(interval)
			case 11:
				pending = false
			case 7:
				return errors.New("reconnect requested")
			case 9:
				invalid = string(p.Data) != "true"
				return errors.New("invalid session")
			case 0:
				if p.Type == "READY" {
					var ready struct {
						ID   string `json:"session_id"`
						URL  string `json:"resume_gateway_url"`
						User struct{ ID, Username string }
					}
					if e = json.Unmarshal(p.Data, &ready); e != nil {
						return e
					}
					s.id = ready.ID
					s.resume = ready.URL
					s.bot = ready.User.ID
					s.user = ready.User.Username
					a.set("connected", s.user)
				} else if p.Type == "RESUMED" {
					a.set("connected", s.user)
				} else if p.Type == "MESSAGE_CREATE" || p.Type == "THREAD_CREATE" || p.Type == "THREAD_UPDATE" || p.Type == "INTERACTION_CREATE" {
					select {
					case events <- p:
					default:
						return errors.New("gateway queue full")
					}
				}
				if p.Sequence != nil {
					s.seq = p.Sequence
				}
			}
		}
	}
}
