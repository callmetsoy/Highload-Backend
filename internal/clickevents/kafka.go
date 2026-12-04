package clickevents

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/segmentio/kafka-go"
)

type Event struct {
	ID         string    `json:"id"`
	ShortCode  string    `json:"short_code"`
	OccurredAt time.Time `json:"occurred_at"`
}

type Enqueuer interface {
	Enqueue(shortCode string) bool
}

type Publisher struct {
	writer    *kafka.Writer
	queue     chan Event
	ctx       context.Context
	cancel    context.CancelFunc
	mu        sync.RWMutex
	closed    bool
	done      chan struct{}
	dropped   atomic.Uint64
	closeOnce sync.Once
	closeErr  error
}

func NewPublisher(brokers []string, topic string, bufferSize int) (*Publisher, error) {
	if len(brokers) == 0 || topic == "" || bufferSize < 1 {
		return nil, errors.New("Kafka brokers, topic, and a positive queue size are required")
	}
	ctx, cancel := context.WithCancel(context.Background())
	p := &Publisher{
		writer: &kafka.Writer{
			Addr:         kafka.TCP(brokers...),
			Topic:        topic,
			Balancer:     &kafka.Hash{},
			RequiredAcks: kafka.RequireAll,
		},
		queue:  make(chan Event, bufferSize),
		ctx:    ctx,
		cancel: cancel,
		done:   make(chan struct{}),
	}
	go p.run()
	return p, nil
}

func (p *Publisher) Enqueue(shortCode string) bool {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		log.Printf("generate click event id: %v", err)
		p.dropped.Add(1)
		return false
	}
	event := Event{ID: hex.EncodeToString(id[:]), ShortCode: shortCode, OccurredAt: time.Now().UTC()}

	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.closed {
		p.dropped.Add(1)
		return false
	}
	select {
	case p.queue <- event:
		return true
	default:
		p.dropped.Add(1)
		return false
	}
}

func (p *Publisher) Dropped() uint64 {
	return p.dropped.Load()
}

func (p *Publisher) Close() error {
	p.closeOnce.Do(func() {
		p.mu.Lock()
		p.closed = true
		close(p.queue)
		p.mu.Unlock()

		timer := time.NewTimer(10 * time.Second)
		select {
		case <-p.done:
		case <-timer.C:
			p.cancel()
			<-p.done
		}
		timer.Stop()
		p.cancel()
		p.closeErr = p.writer.Close()
	})
	return p.closeErr
}

func (p *Publisher) run() {
	defer close(p.done)
	const maxBatchSize = 100
	batch := make([]Event, 0, maxBatchSize)
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()

	flush := func() {
		if len(batch) == 0 {
			return
		}
		messages := make([]kafka.Message, 0, len(batch))
		for _, event := range batch {
			payload, err := json.Marshal(event)
			if err != nil {
				log.Printf("encode click event %q: %v", event.ID, err)
				p.dropped.Add(1)
				continue
			}
			messages = append(messages, kafka.Message{
				Key:   []byte(event.ShortCode),
				Value: payload,
				Time:  event.OccurredAt,
			})
		}
		if len(messages) == 0 {
			batch = batch[:0]
			return
		}
		var publishErr error
		for attempt := 0; attempt < 3; attempt++ {
			ctx, cancel := context.WithTimeout(p.ctx, 2*time.Second)
			publishErr = p.writer.WriteMessages(ctx, messages...)
			cancel()
			if publishErr == nil {
				break
			}
			if attempt < 2 && !wait(p.ctx, time.Duration(1<<attempt)*100*time.Millisecond) {
				break
			}
		}
		if publishErr != nil {
			p.dropped.Add(uint64(len(messages)))
			log.Printf("publish %d click events after retries: %v", len(messages), publishErr)
		}
		batch = batch[:0]
	}

	for {
		if p.ctx.Err() != nil {
			p.dropped.Add(uint64(len(batch) + len(p.queue)))
			return
		}
		select {
		case event, ok := <-p.queue:
			if !ok {
				flush()
				return
			}
			batch = append(batch, event)
			if len(batch) >= maxBatchSize {
				flush()
			}
		case <-ticker.C:
			flush()
		case <-p.ctx.Done():
		}
	}
}

type clickRecorder interface {
	RecordClick(ctx context.Context, eventID, shortCode string, occurredAt time.Time) error
}

func RunConsumer(ctx context.Context, brokers []string, topic, groupID string, recorder clickRecorder) error {
	if len(brokers) == 0 || topic == "" || groupID == "" || recorder == nil {
		return errors.New("Kafka brokers, topic, group ID, and click recorder are required")
	}
	reader := kafka.NewReader(kafka.ReaderConfig{
		Brokers:        brokers,
		Topic:          topic,
		GroupID:        groupID,
		MinBytes:       1,
		MaxBytes:       10e6,
		CommitInterval: 0,
	})
	defer reader.Close()

	for {
		message, err := reader.FetchMessage(ctx)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return nil
			}
			log.Printf("read click event: %v", err)
			if !wait(ctx, time.Second) {
				return nil
			}
			continue
		}

		var event Event
		if err := json.Unmarshal(message.Value, &event); err != nil || event.ID == "" || event.ShortCode == "" || event.OccurredAt.IsZero() {
			log.Printf("discard invalid click event at offset %d: %v", message.Offset, err)
			if err := reader.CommitMessages(ctx, message); err != nil {
				return fmt.Errorf("commit invalid click event: %w", err)
			}
			continue
		}
		for {
			if err := recorder.RecordClick(ctx, event.ID, event.ShortCode, event.OccurredAt); err == nil {
				break
			} else {
				log.Printf("persist click event %q: %v", event.ID, err)
			}
			if !wait(ctx, time.Second) {
				return nil
			}
		}
		if err := reader.CommitMessages(ctx, message); err != nil {
			return fmt.Errorf("commit click event %q: %w", event.ID, err)
		}
	}
}

func wait(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
