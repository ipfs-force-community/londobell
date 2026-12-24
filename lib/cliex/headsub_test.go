package cliex

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/filecoin-project/lotus/api"
	"github.com/filecoin-project/lotus/api/v0api"
	"github.com/filecoin-project/lotus/chain/types"
)

type fakeNode struct {
	v0api.FullNodeStruct
	notifyCalls atomic.Int32
	notify      func(call int32, ctx context.Context) (<-chan []*api.HeadChange, error)
}

func (f *fakeNode) GetAppropriateAPI() v0api.FullNode { return f }

func (f *fakeNode) ChainNotify(ctx context.Context) (<-chan []*api.HeadChange, error) {
	return f.notify(f.notifyCalls.Add(1), ctx)
}

func (f *fakeNode) ChainHead(context.Context) (*types.TipSet, error) {
	return nil, errors.New("head unavailable")
}

// hang 模拟 go-jsonrpc 丢响应：无视 ctx，永不返回。
func hang() { select {} }

func waitCalls(t *testing.T, f *fakeNode, want int32) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for f.notifyCalls.Load() < want {
		if time.Now().After(deadline) {
			t.Fatalf("ChainNotify 只被调用 %d 次，期望至少 %d 次", f.notifyCalls.Load(), want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// 2026-12-24 主网现场：重订阅时 ChainNotify 永不返回，主循环再也收不到 head。
func TestWatchRecoversFromHungChainNotify(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	f := &fakeNode{notify: func(call int32, _ context.Context) (<-chan []*api.HeadChange, error) {
		if call == 1 {
			hang()
		}
		return make(chan []*api.HeadChange), nil
	}}
	h := &HeadSub{full: f, interval: time.Millisecond, notifyTimeout: 20 * time.Millisecond, silenceLimit: time.Hour}
	if _, err := h.Sub(ctx); err != nil {
		t.Fatal(err)
	}
	waitCalls(t, f, 2)
}

// 订阅建立后静默死亡（channel 不关闭也不来数据）时必须重建，并释放旧订阅。
func TestWatchRelistensOnSilence(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	released := make(chan struct{})
	f := &fakeNode{notify: func(call int32, subCtx context.Context) (<-chan []*api.HeadChange, error) {
		if call == 1 {
			go func() { <-subCtx.Done(); close(released) }()
		}
		return make(chan []*api.HeadChange), nil
	}}
	h := &HeadSub{full: f, interval: time.Millisecond, notifyTimeout: time.Second, silenceLimit: 30 * time.Millisecond}
	if _, err := h.Sub(ctx); err != nil {
		t.Fatal(err)
	}
	waitCalls(t, f, 2)
	select {
	case <-released:
	case <-time.After(5 * time.Second):
		t.Fatal("旧订阅的 ctx 未被取消")
	}
}

// 持续有 head change 时不得误触发重订阅。
func TestWatchKeepsActiveSubscription(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ch := make(chan []*api.HeadChange)
	f := &fakeNode{notify: func(int32, context.Context) (<-chan []*api.HeadChange, error) { return ch, nil }}
	h := &HeadSub{full: f, interval: time.Millisecond, notifyTimeout: time.Second, silenceLimit: 300 * time.Millisecond}
	if _, err := h.Sub(ctx); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		ch <- nil
		time.Sleep(30 * time.Millisecond)
	}
	if n := f.notifyCalls.Load(); n != 1 {
		t.Fatalf("活跃订阅被重建，ChainNotify 调用 %d 次", n)
	}
}

func TestCallRetryStall(t *testing.T) {
	t.Run("卡死后重发成功", func(t *testing.T) {
		var calls atomic.Int32
		v, err := CallRetryStall(context.Background(), 20*time.Millisecond, "t", func(context.Context) (int, error) {
			if calls.Add(1) == 1 {
				hang()
			}
			return 7, nil
		})
		if err != nil || v != 7 || calls.Load() != 2 {
			t.Fatalf("v=%d err=%v calls=%d", v, err, calls.Load())
		}
	})
	t.Run("节点明确报错不重发", func(t *testing.T) {
		var calls atomic.Int32
		want := errors.New("ipld: could not find x")
		_, err := CallRetryStall(context.Background(), time.Second, "t", func(context.Context) (int, error) {
			calls.Add(1)
			return 0, want
		})
		if !errors.Is(err, want) || calls.Load() != 1 {
			t.Fatalf("err=%v calls=%d", err, calls.Load())
		}
	})
	t.Run("一直卡死时服从调用方 deadline", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
		defer cancel()
		_, err := CallRetryStall(ctx, 20*time.Millisecond, "t", func(context.Context) (int, error) {
			hang()
			return 0, nil
		})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err=%v", err)
		}
	})
}
