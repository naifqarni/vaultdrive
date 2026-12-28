package store

import (
	"context"
	"testing"
	"time"
)

func TestNotifyListen(t *testing.T) {
	st := openTest(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	connected := make(chan struct{}, 4)
	got := make(chan string, 4)
	go st.Listen(ctx, "vd_test", func() { connected <- struct{}{} }, func(p string) { got <- p })
	select {
	case <-connected:
	case <-time.After(5 * time.Second):
		t.Fatal("never listened")
	}
	sys := System(context.Background(), "test")
	if err := Notify(sys, st.With(sys), "vd_test", "network:t1"); err != nil {
		t.Fatal(err)
	}
	select {
	case p := <-got:
		if p != "network:t1" {
			t.Fatalf("payload %q", p)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no message")
	}
}
