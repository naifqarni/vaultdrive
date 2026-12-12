package blobtest

import (
	"context"
	"errors"
	"io"
	"sync/atomic"
	"time"

	"github.com/naifqarni/vaultdrive/internal/blobstore"
)

// ErrInjected is the error a [Faulty] store fails with.
var ErrInjected = errors.New("injected block store failure")

// Faulty wraps a store and fails the operations its switches turn on, to
// test how callers live with a backend that is down or flaky. The switches
// may be flipped while the store is in use.
type Faulty struct {
	blobstore.Store
	// FailWrites fails Put, Copy and Delete.
	FailWrites atomic.Bool
	// FailOpen fails Open.
	FailOpen atomic.Bool
	// FailList fails List.
	FailList atomic.Bool
	// FailReadAfter, when above 0, makes every opened block fail to read
	// once that many bytes were read from it.
	FailReadAfter atomic.Int64
	// Hang makes Put, Copy, Delete and Open wait until their context
	// ends, as a store that stopped answering does.
	Hang atomic.Bool
	// Stuck makes Put and Open block, ignoring their context, until
	// Unstick is called: a local disk that hangs.
	stuck atomic.Pointer[chan struct{}]
	// BeforePut, when set, is called with the key of every Put before it
	// reaches the wrapped store; a test can hold a write there.
	BeforePut atomic.Pointer[func(id string)]
	// Puts counts the Put calls that reached the wrapped store.
	Puts atomic.Int64
}

// NewFaulty wraps s.
func NewFaulty(s blobstore.Store) *Faulty { return &Faulty{Store: s} }

// Down turns every failure on or off.
func (f *Faulty) Down(down bool) {
	f.FailWrites.Store(down)
	f.FailOpen.Store(down)
	f.FailList.Store(down)
}

// Stick makes calls block, whatever their context, until Unstick.
func (f *Faulty) Stick() {
	c := make(chan struct{})
	f.stuck.Store(&c)
}

// Unstick releases the calls that Stick blocked.
func (f *Faulty) Unstick() {
	if c := f.stuck.Swap(nil); c != nil {
		close(*c)
	}
}

// hang waits for ctx when Hang is on, and until Unstick after Stick.
func (f *Faulty) hang(ctx context.Context) error {
	if c := f.stuck.Load(); c != nil {
		<-*c
	}
	if !f.Hang.Load() {
		return nil
	}
	<-ctx.Done()
	return ctx.Err()
}

func (f *Faulty) Put(ctx context.Context, id string, r io.Reader, size int64) error {
	if err := f.hang(ctx); err != nil {
		return err
	}
	if f.FailWrites.Load() {
		return ErrInjected
	}
	if hook := f.BeforePut.Load(); hook != nil {
		(*hook)(id)
	}
	f.Puts.Add(1)
	return f.Store.Put(ctx, id, r, size)
}

func (f *Faulty) Copy(ctx context.Context, src, dst string) error {
	if err := f.hang(ctx); err != nil {
		return err
	}
	if f.FailWrites.Load() {
		return ErrInjected
	}
	return f.Store.Copy(ctx, src, dst)
}

func (f *Faulty) Delete(ctx context.Context, id string) error {
	if err := f.hang(ctx); err != nil {
		return err
	}
	if f.FailWrites.Load() {
		return ErrInjected
	}
	return f.Store.Delete(ctx, id)
}

func (f *Faulty) List(ctx context.Context, fn func(string, time.Time) error) error {
	if f.FailList.Load() {
		return ErrInjected
	}
	return f.Store.List(ctx, fn)
}

func (f *Faulty) Open(ctx context.Context, id string) (blobstore.Object, error) {
	if err := f.hang(ctx); err != nil {
		return nil, err
	}
	if f.FailOpen.Load() {
		return nil, ErrInjected
	}
	o, err := f.Store.Open(ctx, id)
	if err != nil {
		return nil, err
	}
	if n := f.FailReadAfter.Load(); n > 0 {
		return &faultyObject{Object: o, left: n}, nil
	}
	return o, nil
}

// faultyObject fails reads once left bytes were read.
type faultyObject struct {
	blobstore.Object
	left int64
}

func (o *faultyObject) Read(p []byte) (int, error) {
	if o.left <= 0 {
		return 0, ErrInjected
	}
	if int64(len(p)) > o.left {
		p = p[:o.left]
	}
	n, err := o.Object.Read(p)
	o.left -= int64(n)
	return n, err
}
