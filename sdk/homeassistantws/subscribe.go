package homeassistantws

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/katbyte/pandorest/client"
)

// Subscription is the events one command asked Home Assistant to send, for as long as it is open. It ends when it is closed, and when its
// connection goes away: Home Assistant forgets a subscription with the connection it came over, so a caller that wants the events again
// subscribes again.
type Subscription struct {
	link   *link
	id     int
	handle func(event json.RawMessage)

	mu    sync.Mutex
	queue []json.RawMessage
	ended bool
	err   error
	wake  chan struct{}
	done  chan struct{}
}

// Subscribe sends a command that subscribes (subscribe_events, subscribe_trigger, render_template) and hands every event it
// brings to handle, one at a time and in the order they came, on a goroutine of the subscription's own. fields is the command's fields as one
// record, or nil. A slow handle holds up its own events and nothing else: they wait in memory, so one that never returns never lets go of them.
//
// A connection made ReadsOnly refuses a subscription like any other command it is not told only reads.
func (c *Conn) Subscribe(ctx context.Context, method string, fields any, handle func(event json.RawMessage)) (*Subscription, error) {
	if c.isRead != nil && !c.isRead(method) {
		return nil, fmt.Errorf("%s: %w", method, ErrOnlyReads)
	}
	if handle == nil {
		return nil, fmt.Errorf("%s: a subscription needs something to hand its events to", method)
	}

	var params []any
	if fields != nil {
		params = []any{fields}
	}
	message, err := record(method, params)
	if err != nil {
		return nil, err
	}

	l, err := c.connected(ctx)
	if err != nil {
		return nil, err
	}

	ctx, cancel := withDeadline(ctx)
	defer cancel()

	sub := &Subscription{link: l, handle: handle, wake: make(chan struct{}, 1), done: make(chan struct{})}
	go sub.run()

	got, err := l.ask(ctx, method, message, sub)
	if err != nil {
		sub.end(nil)

		return nil, fmt.Errorf("%s: %w", method, err)
	}
	if !got.Success {
		sub.end(nil)

		return nil, &client.CallError{Method: method, Message: got.Error.Message, ErrName: got.Error.Code, Reason: got.Error.Message}
	}

	return sub, nil
}

// Done is closed when the subscription has ended and handle has returned for the last time.
func (s *Subscription) Done() <-chan struct{} { return s.done }

// Err is why the subscription ended: nil while it is open and when it was closed, and ErrLost when its connection went away.
func (s *Subscription) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.err
}

// Close ends the subscription: Home Assistant is told to stop, and events not yet handed over are dropped. handle may be finishing one event as
// Close returns; Done says when it has. Closing one that has already ended does nothing.
func (s *Subscription) Close(ctx context.Context) error {
	s.mu.Lock()
	ended := s.ended
	s.ended, s.queue = true, nil
	s.mu.Unlock()

	if ended {
		return nil
	}

	s.link.forget(s.id)
	s.nudge()

	ctx, cancel := withDeadline(ctx)
	defer cancel()

	number, _ := json.Marshal(s.id)
	got, err := s.link.ask(ctx, "unsubscribe_events", map[string]json.RawMessage{"subscription": number}, nil)

	switch {
	case errors.Is(err, ErrLost):
		// the connection went, and the subscription with it
		return nil
	case err != nil:
		return fmt.Errorf("ending the subscription: %w", err)
	case !got.Success:
		return &client.CallError{Method: "unsubscribe_events", Message: got.Error.Message, ErrName: got.Error.Code, Reason: got.Error.Message}
	}

	return nil
}

// push queues one event for handle. It never waits, so the connection's listener is never held up by a subscription.
func (s *Subscription) push(event json.RawMessage) {
	s.mu.Lock()
	if !s.ended {
		s.queue = append(s.queue, event)
	}
	s.mu.Unlock()

	s.nudge()
}

// end marks the subscription over, for the reason given the first time.
func (s *Subscription) end(err error) {
	s.mu.Lock()
	if !s.ended {
		s.ended, s.err = true, err
	}
	s.mu.Unlock()

	s.nudge()
}

// nudge wakes the goroutine that hands events over, if it is asleep.
func (s *Subscription) nudge() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// run hands queued events to handle until the subscription has ended and none are left.
func (s *Subscription) run() {
	defer close(s.done)

	for range s.wake {
		for {
			s.mu.Lock()
			if len(s.queue) == 0 {
				ended := s.ended
				s.mu.Unlock()

				if ended {
					return
				}

				break
			}
			event := s.queue[0]
			s.queue = s.queue[1:]
			s.mu.Unlock()

			s.handle(event)
		}
	}
}
