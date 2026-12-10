package server

import (
	"testing"
	"time"
)

func TestLimiterBucket(t *testing.T) {
	l := newLimiter(60) // 1 per second, burst 30
	now := time.Unix(1000, 0)
	for i := range 30 {
		if ok, _ := l.take("a", now); !ok {
			t.Fatalf("request %d refused within the burst", i)
		}
	}
	ok, wait := l.take("a", now)
	if ok || wait <= 0 || wait > time.Second {
		t.Fatalf("over the burst: ok=%v wait=%v", ok, wait)
	}
	if ok, _ := l.take("b", now); !ok {
		t.Fatal("another key was limited")
	}
	if ok, _ := l.take("a", now.Add(1100*time.Millisecond)); !ok {
		t.Fatal("no refill after a second")
	}
}

func TestLimiterBounded(t *testing.T) {
	l := newLimiter(60)
	now := time.Unix(1000, 0)
	for i := range limiterShards*maxShardBuckets + 5000 {
		l.take(string(rune(i)), now)
	}
	total := 0
	for i := range l.shard {
		total += len(l.shard[i].buckets)
	}
	if total > limiterShards*maxShardBuckets {
		t.Fatalf("%d buckets kept", total)
	}
}
