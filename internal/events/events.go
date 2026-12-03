// Package events is the in-process pub/sub hub behind GET /events.
//
// Each subscriber has a buffered channel of encoded SSE frames. An event is
// encoded once, then handed to every matching subscriber without blocking:
// a subscriber whose buffer is full is dropped (its channel is closed), and
// its browser reconnects and reloads. Nothing is replayed.
package events

import (
	"bytes"
	"encoding/json"
	"sync"
)

// bufferSize is how many frames a subscriber may fall behind.
const bufferSize = 64

// Sub is one open event stream.
type Sub struct {
	UserID int64
	// C delivers encoded frames. It is closed when the hub drops the
	// subscriber or shuts down.
	C chan []byte

	admin bool
}

// Hub routes events to subscribers.
type Hub struct {
	mu     sync.Mutex
	subs   map[*Sub]struct{}
	closed bool
}

// NewHub returns an empty hub.
func NewHub() *Hub { return &Hub{subs: map[*Sub]struct{}{}} }

// Subscribe registers a stream. On a closed hub the returned channel is
// already closed.
func (h *Hub) Subscribe(userID int64, admin bool) *Sub {
	s := &Sub{UserID: userID, C: make(chan []byte, bufferSize), admin: admin}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		close(s.C)
		return s
	}
	h.subs[s] = struct{}{}
	return s
}

// SetAdmin updates whether s receives admin events (the role can change
// while a stream is open).
func (h *Hub) SetAdmin(s *Sub, admin bool) {
	h.mu.Lock()
	s.admin = admin
	h.mu.Unlock()
}

// Unsubscribe removes s. It is safe to call more than once.
func (h *Hub) Unsubscribe(s *Sub) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.subs[s]; ok {
		delete(h.subs, s)
		close(s.C)
	}
}

// Publish sends an event to every stream of userID.
func (h *Hub) Publish(userID int64, name string, data any) {
	h.publish(name, data, func(s *Sub) bool { return s.UserID == userID })
}

// PublishAdmins sends an event to every admin's streams.
func (h *Hub) PublishAdmins(name string, data any) {
	h.publish(name, data, func(s *Sub) bool { return s.admin })
}

func (h *Hub) publish(name string, data any, match func(*Sub) bool) {
	frame, err := Frame(name, data)
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subs {
		if !match(s) {
			continue
		}
		select {
		case s.C <- frame:
		default:
			delete(h.subs, s)
			close(s.C)
		}
	}
}

// Close drops every subscriber; later subscriptions are closed at once.
func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	for s := range h.subs {
		delete(h.subs, s)
		close(s.C)
	}
}

// Len returns the number of open streams.
func (h *Hub) Len() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}

// Frame encodes one SSE event. JSON never contains a raw newline, so the
// data fits on one "data:" line.
func Frame(name string, data any) ([]byte, error) {
	b, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	buf.Grow(len(name) + len(b) + 16)
	buf.WriteString("event: ")
	buf.WriteString(name)
	buf.WriteString("\ndata: ")
	buf.Write(b)
	buf.WriteString("\n\n")
	return buf.Bytes(), nil
}
