package reconciler

import (
	"io"
	"sync"
)

type LogBus struct {
	mu       sync.Mutex
	buffers  map[string][]byte
	subs     map[string]map[chan []byte]struct{}
	finished map[string]bool
}

func NewLogBus() *LogBus {
	return &LogBus{
		buffers:  map[string][]byte{},
		subs:     map[string]map[chan []byte]struct{}{},
		finished: map[string]bool{},
	}
}

type busWriter struct {
	bus *LogBus
	key string
}

func (w busWriter) Write(p []byte) (int, error) {
	w.bus.publish(w.key, p)
	return len(p), nil
}

func (b *LogBus) Writer(key string) io.Writer { return busWriter{bus: b, key: key} }

func (b *LogBus) publish(key string, p []byte) {
	b.mu.Lock()
	defer b.mu.Unlock()
	cp := make([]byte, len(p))
	copy(cp, p)
	b.buffers[key] = append(b.buffers[key], cp...)
	for ch := range b.subs[key] {
		select {
		case ch <- cp:
		default:
		}
	}
}

func (b *LogBus) Subscribe(key string) ([]byte, chan []byte, func(), bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	hist := make([]byte, len(b.buffers[key]))
	copy(hist, b.buffers[key])
	if b.finished[key] {
		return hist, nil, func() {}, true
	}
	ch := make(chan []byte, 256)
	if b.subs[key] == nil {
		b.subs[key] = map[chan []byte]struct{}{}
	}
	b.subs[key][ch] = struct{}{}
	unsub := func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if _, ok := b.subs[key][ch]; !ok {
			return
		}
		delete(b.subs[key], ch)
		close(ch)
	}
	return hist, ch, unsub, false
}

func (b *LogBus) Close(key string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.finished[key] {
		return
	}
	b.finished[key] = true
	for ch := range b.subs[key] {
		close(ch)
	}
	delete(b.subs, key)
}
