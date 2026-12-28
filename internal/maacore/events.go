package maacore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"unicode/utf8"
	"unsafe"
)

// Event contains an AsstMsg and its JSON object. Numbers remain json.Number.
// Event data belongs to the caller and outlives the native callback.
type Event struct {
	Code int32
	Data map[string]any
}

type rawEvent struct {
	code int32
	data []byte
}

const (
	maxEvents     = 2048
	maxEventBytes = 32 << 20
)

var (
	sinks       sync.Map // uintptr cookie -> *inbox, never a native handle
	nextCookie  atomic.Uintptr
	errOverflow = errors.New("核心回调队列已满，执行结果未知")
)

type inbox struct {
	events chan rawEvent
	failed chan struct{}
	once   sync.Once
	bytes  atomic.Int64
}

func registerInbox() (*inbox, uintptr) {
	q := &inbox{events: make(chan rawEvent, maxEvents), failed: make(chan struct{})}
	token := nextCookie.Add(1)
	sinks.Store(token, q)
	return q, token
}

// Never close the event channel: a callback may already have looked up its
// inbox when AsstDestroy returns. Late callbacks cannot enter a newer session.
func receive(code int32, details *byte, token uintptr) {
	dst, ok := sinks.Load(token)
	if !ok || details == nil {
		return
	}
	q := dst.(*inbox)
	if q.overflowed() {
		return
	}
	// MaaCore lends a NUL-terminated string valid only until return.
	n := 0
	for ; n < maxEventBytes; n++ {
		if *(*byte)(unsafe.Add(unsafe.Pointer(details), n)) == 0 {
			break
		}
	}
	if n == maxEventBytes || q.bytes.Add(int64(n)) > maxEventBytes {
		q.fail()
		return
	}
	e := rawEvent{code: code, data: bytes.Clone(unsafe.Slice(details, n))}
	select {
	case q.events <- e:
	default:
		q.fail()
	}
}

func (q *inbox) fail() { q.once.Do(func() { close(q.failed) }) }

func (q *inbox) overflowed() bool {
	select {
	case <-q.failed:
		return true
	default:
		return false
	}
}

func (q *inbox) read(ctx context.Context) (rawEvent, error) {
	if err := ctx.Err(); err != nil {
		return rawEvent{}, err
	}
	select {
	case <-ctx.Done():
		return rawEvent{}, ctx.Err()
	case <-q.failed:
		return rawEvent{}, errOverflow
	case e := <-q.events:
		return e, nil
	}
}

func (q *inbox) decode(raw rawEvent) (Event, error) {
	q.bytes.Add(-int64(len(raw.data)))
	if q.overflowed() {
		return Event{}, errOverflow
	}
	e := Event{Code: raw.code}
	dec := json.NewDecoder(bytes.NewReader(raw.data))
	dec.UseNumber()
	if err := dec.Decode(&e.Data); err != nil || !utf8.Valid(raw.data) || len(bytes.TrimSpace(raw.data[dec.InputOffset():])) != 0 {
		return Event{}, fmt.Errorf("核心回调 %d 数据无效", raw.code)
	}
	return e, nil
}

// Next waits for one callback on the owning goroutine. A deadline allows the
// worker to poll other input without handing the native handle to a reader.
func (c *Core) Next(ctx context.Context) (Event, error) {
	if err := c.ready(); err != nil {
		return Event{}, err
	}
	if err := ctx.Err(); err != nil {
		return Event{}, err
	}
	if len(c.pending) != 0 {
		e := c.pending[0]
		c.pending[0] = rawEvent{}
		c.pending = c.pending[1:]
		return c.inbox.decode(e)
	}
	e, err := c.inbox.read(ctx)
	if err != nil {
		return Event{}, err
	}
	return c.inbox.decode(e)
}
