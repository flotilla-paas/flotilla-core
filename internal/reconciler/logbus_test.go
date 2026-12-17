package reconciler

import (
	"fmt"
	"sync"
	"testing"
)

func TestUnsubAfterCloseDoesNotPanic(t *testing.T) {
	bus := NewLogBus()
	_, ch, unsub, finished := bus.Subscribe("rel-1")
	if finished {
		t.Fatal("expected live subscription")
	}
	bus.Close("rel-1")
	if _, ok := <-ch; ok {
		t.Fatal("expected channel closed by Close")
	}
	unsub()
	unsub()
}

func TestCloseAfterUnsubDoesNotPanic(t *testing.T) {
	bus := NewLogBus()
	_, ch, unsub, _ := bus.Subscribe("rel-1")
	unsub()
	unsub()
	bus.Close("rel-1")
	bus.Close("rel-1")
	if _, ok := <-ch; ok {
		t.Fatal("expected channel closed by unsub")
	}
}

func TestPublishBeforeCloseIsDeliveredAndRetained(t *testing.T) {
	bus := NewLogBus()
	hist, ch, unsub, finished := bus.Subscribe("rel-1")
	if finished {
		t.Fatal("expected live subscription")
	}
	if len(hist) != 0 {
		t.Fatalf("history = %q, want empty", hist)
	}
	if _, err := bus.Writer("rel-1").Write([]byte("first\n")); err != nil {
		t.Fatalf("write: %v", err)
	}
	select {
	case got := <-ch:
		if string(got) != "first\n" {
			t.Fatalf("live data = %q, want %q", got, "first\n")
		}
	default:
		t.Fatal("expected live delivery before Close")
	}
	bus.Close("rel-1")
	if _, ok := <-ch; ok {
		t.Fatal("expected channel closed by Close")
	}
	unsub()
}

func TestLateSubscriberAfterCloseGetsHistory(t *testing.T) {
	bus := NewLogBus()
	if _, err := bus.Writer("rel-1").Write([]byte("hello\n")); err != nil {
		t.Fatalf("write: %v", err)
	}
	bus.Close("rel-1")
	hist, ch, unsub, finished := bus.Subscribe("rel-1")
	if !finished {
		t.Fatal("expected finished subscription")
	}
	if ch != nil {
		t.Fatal("expected no live channel")
	}
	if string(hist) != "hello\n" {
		t.Fatalf("history = %q, want %q", hist, "hello\n")
	}
	unsub()
}

func TestConcurrentSubscribePublishUnsubClose(t *testing.T) {
	bus := NewLogBus()
	const key = "rel-concurrent"
	const rounds = 100
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < rounds; j++ {
				_, _, unsub, finished := bus.Subscribe(key)
				if !finished {
					unsub()
				}
			}
		}()
	}
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < rounds; j++ {
				if _, err := bus.Writer(key).Write([]byte("line\n")); err != nil {
					t.Errorf("write: %v", err)
					return
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < rounds; j++ {
			bus.Close(key)
		}
	}()
	wg.Wait()
	want := 4 * rounds * len("line\n")
	hist, _, unsub, finished := bus.Subscribe(key)
	if !finished {
		t.Fatal("expected finished subscription after concurrent Close")
	}
	if len(hist) != want {
		t.Fatalf("history length = %d, want %d", len(hist), want)
	}
	unsub()
}

func TestConcurrentUnsubAndCloseChannelsClosedOnce(t *testing.T) {
	bus := NewLogBus()
	for i := 0; i < 200; i++ {
		key := fmt.Sprintf("rel-%d", i)
		_, ch, unsub, _ := bus.Subscribe(key)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			unsub()
		}()
		go func() {
			defer wg.Done()
			bus.Close(key)
		}()
		wg.Wait()
		if _, ok := <-ch; ok {
			t.Fatalf("key %d: expected closed channel", i)
		}
	}
}
