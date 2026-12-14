// Package pubsub carries subscription events between gateway replicas through Redis: a mutation on one replica
// publishes, and every replica delivers the event to its own subscribers.
package pubsub

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"

	"github.com/redis/go-redis/v9"

	"github.com/benjsicam/fullstack-react-golang-graphql-microservices/internal/logging"
)

// The topics of the subscriptions.
const (
	PostAdded    = "postAdded"
	CommentAdded = "commentAdded"
)

// channelPrefix prefixes the Redis channels of the topics.
const channelPrefix = "gateway:subscriptions:"

// How many events a slow subscriber may fall behind before it misses some.
const subscriberBuffer = 64

// PubSub publishes events to Redis and delivers those of every replica to the local subscribers, over one Redis
// connection.
type PubSub struct {
	redis  redis.UniversalClient
	logger *slog.Logger

	mu          sync.Mutex
	subscribers map[string]map[chan []byte]struct{}
	pubsub      *redis.PubSub
}

// New is a PubSub on a Redis client.
func New(client redis.UniversalClient, logger *slog.Logger) *PubSub {
	return &PubSub{redis: client, logger: logger, subscribers: map[string]map[chan []byte]struct{}{}}
}

// Publish publishes an event to a topic, as JSON.
func (p *PubSub) Publish(ctx context.Context, topic string, event any) error {
	data, err := json.Marshal(event)
	if err != nil {
		return err
	}

	return p.redis.Publish(ctx, channelPrefix+topic, data).Err()
}

// Subscribe delivers the events of a topic, decoded, until ctx is done; then it closes the channel. keep filters the
// events.
func Subscribe[T any](ctx context.Context, p *PubSub, topic string, keep func(*T) bool) (<-chan *T, error) {
	raw, err := p.subscribe(ctx, topic)
	if err != nil {
		return nil, err
	}

	events := make(chan *T)

	go func() {
		defer close(events)
		defer p.unsubscribe(topic, raw)

		for {
			select {
			case <-ctx.Done():
				return
			case data := <-raw:
				event := new(T)
				if err := json.Unmarshal(data, event); err != nil {
					p.logger.WarnContext(ctx, "Subscription event not decoded", "topic", topic, logging.Err(err))

					continue
				}

				if keep != nil && !keep(event) {
					continue
				}

				select {
				case events <- event:
				case <-ctx.Done():
					return
				}
			}
		}
	}()

	return events, nil
}

// Close stops listening to Redis.
func (p *PubSub) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.pubsub != nil {
		return p.pubsub.Close()
	}

	return nil
}

func (p *PubSub) subscribe(ctx context.Context, topic string) (chan []byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.pubsub == nil {
		p.pubsub = p.redis.Subscribe(context.WithoutCancel(ctx))
		go p.listen(p.pubsub)
	}

	if _, ok := p.subscribers[topic]; !ok {
		if err := p.pubsub.Subscribe(ctx, channelPrefix+topic); err != nil {
			return nil, err
		}

		p.subscribers[topic] = map[chan []byte]struct{}{}
	}

	channel := make(chan []byte, subscriberBuffer)
	p.subscribers[topic][channel] = struct{}{}

	return channel, nil
}

func (p *PubSub) unsubscribe(topic string, channel chan []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()

	delete(p.subscribers[topic], channel)
}

func (p *PubSub) listen(ps *redis.PubSub) {
	for message := range ps.Channel() {
		topic := message.Channel[len(channelPrefix):]

		p.mu.Lock()
		for channel := range p.subscribers[topic] {
			select {
			case channel <- []byte(message.Payload):
			default:
				p.logger.Warn("Subscriber too slow: event dropped", "topic", topic)
			}
		}
		p.mu.Unlock()
	}
}
