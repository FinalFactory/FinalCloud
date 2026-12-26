package email

import (
	"context"
	"encoding/json"
	"errors"
	sdk "github.com/finalfactory/finalcloud/sdk/go"
	"github.com/nats-io/nats.go"
	"log"
	"time"
)

// A single ordered durable prevents an enrichment overtaking a slow attachment download.
func (a *Adapter) Consume(ctx context.Context, js nats.JetStreamContext) {
	const name = "desk-mail"
	filters := []string{sdk.SubjectMailReceived, sdk.SubjectMailEnriched, sdk.SubjectMailUpdated}
	for ctx.Err() == nil {
		_, e := js.AddConsumer(sdk.StreamName, &nats.ConsumerConfig{Durable: name, FilterSubjects: filters, AckPolicy: nats.AckExplicitPolicy, AckWait: 3 * time.Minute, MaxDeliver: 8, MaxAckPending: 1})
		if e == nil {
			var sub *nats.Subscription
			sub, e = js.PullSubscribe("", name, nats.Bind(sdk.StreamName, name))
			if e == nil {
				e = a.consume(ctx, sub)
				sub.Unsubscribe()
			}
		}
		if ctx.Err() != nil {
			return
		}
		log.Printf("Desk mail subscription: %v", e)
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}
func (a *Adapter) consume(ctx context.Context, sub *nats.Subscription) error {
	for ctx.Err() == nil {
		msgs, e := sub.Fetch(1, nats.MaxWait(3*time.Second))
		if errors.Is(e, nats.ErrTimeout) {
			continue
		}
		if e != nil {
			return e
		}
		for _, msg := range msgs {
			var env sdk.Envelope
			if json.Unmarshal(msg.Data, &env) != nil || env.Type != msg.Subject || (env.Source != "core.mail" && !(env.Source == "core.llm-sorter" && env.Type == sdk.SubjectMailEnriched)) {
				msg.Term()
				continue
			}
			work, cancel := context.WithTimeout(ctx, 2*time.Minute)
			e = a.Handle(work, env.Type, env.Payload, false)
			cancel()
			if e != nil {
				log.Printf("Desk %s intake: %v", env.Type, e)
				msg.NakWithDelay(10 * time.Second)
			} else {
				msg.Ack()
			}
		}
	}
	return ctx.Err()
}
