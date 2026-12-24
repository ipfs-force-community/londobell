package cliex

import (
	"context"
	"time"

	"github.com/filecoin-project/lotus/api"

	logging "github.com/ipfs/go-log/v2"

	"github.com/filecoin-project/lotus/chain/store"
	"github.com/filecoin-project/lotus/chain/types"
	"github.com/ipfs-force-community/londobell/common"
)

const (
	minReListenInterval = time.Second
	maxReListenInterval = 10 * time.Second

	nonChanModeInterval = 10 * time.Second

	// notifyCallTimeout 是建立 ChainNotify 订阅的等待上限。
	notifyCallTimeout = 30 * time.Second
	// headCallTimeout 是单次 ChainHead 的等待上限。
	headCallTimeout = 5 * time.Second
	// headSilenceLimit：订阅建立后超过该时长收不到任何 head change，即判定订阅已死并重建。
	// 主网 30 秒一个高度，5 分钟 = 10 个高度，正常链况下不会连续空这么久；误判的代价只是重订阅一次。
	headSilenceLimit = 5 * time.Minute
)

var log = logging.Logger("headsub")

func NewHeadSub(full common.FullNodeApiGetter) (*HeadSub, error) {
	return &HeadSub{
		full:          full,
		interval:      minReListenInterval,
		notifyTimeout: notifyCallTimeout,
		silenceLimit:  headSilenceLimit,
	}, nil
}

type HeadSub struct {
	full     common.FullNodeApiGetter
	interval time.Duration

	notifyTimeout time.Duration
	silenceLimit  time.Duration
}

func (h *HeadSub) Sub(ctx context.Context) (<-chan types.TipSetKey, error) {
	ch := make(chan types.TipSetKey, 16)
	go h.watch(ctx, ch)
	return ch, nil
}

func (h *HeadSub) watch(ctx context.Context, tx chan types.TipSetKey) {
	log.Info("head change loop start")
	defer log.Info("head change loop stop")

	for {
		ch, stopListen, err := h.reListen(ctx)
		if err != nil {
			log.Errorf("failed to listen head change: %s", err)
			return
		}

		cancel := context.CancelFunc(func() {})
		silence := time.NewTimer(h.silenceLimit)

	CHANGES_LOOP:
		for {
			select {
			case <-ctx.Done():
				cancel()
				silence.Stop()
				stopListen()
				return

			case <-silence.C:
				log.Warnw("no head change received, re-listen", "silence", h.silenceLimit.String())
				break CHANGES_LOOP

			case changes, ok := <-ch:
				if !ok {
					break CHANGES_LOOP
				}
				silence.Reset(h.silenceLimit)

				cancel()

				applyCtx, applyCancel := context.WithCancel(ctx)
				cancel = applyCancel
				h.applyChanges(applyCtx, tx, changes)
			}
		}

		cancel()
		silence.Stop()
		stopListen()
	}
}

func (h *HeadSub) applyChanges(ctx context.Context, tx chan types.TipSetKey, changes []*api.HeadChange) {
	idx := -1
	for i := range changes {
		switch changes[i].Type {
		case store.HCCurrent, store.HCApply:
			idx = i
		}
	}

	if idx == -1 {
		return
	}

	tsk := changes[idx].Val.Key()
	go delaySend(ctx, tx, tsk)
}

// reListen 建立一条新的 head 订阅；返回的 CancelFunc 用于释放该订阅。
func (h *HeadSub) reListen(ctx context.Context) (<-chan []*api.HeadChange, context.CancelFunc, error) {
	for {
		ch, stop, err := CallAbandon(ctx, h.notifyTimeout, func(ctx context.Context) (<-chan []*api.HeadChange, error) {
			return h.full.GetAppropriateAPI().ChainNotify(ctx)
		})
		if err == nil {
			h.interval = minReListenInterval
			return ch, stop, nil
		}
		log.Warnf("call ChainNotify: %s, try ChainHead instead", err)

		// we have error here, try use non-chan mode
		ch, stop, err = h.reListenInNonChan(ctx)
		if err == nil {
			h.interval = minReListenInterval
			return ch, stop, nil
		}

		log.Errorf("call ChainHead: %s, will re-call ChainNotify in %s", err, h.interval)
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()

		case <-time.After(h.interval):
			h.interval *= 2
			if h.interval > maxReListenInterval {
				h.interval = maxReListenInterval
			}

		}
	}
}

func (h *HeadSub) chainHead(ctx context.Context) (*types.TipSet, error) {
	head, cancel, err := CallAbandon(ctx, headCallTimeout, func(ctx context.Context) (*types.TipSet, error) {
		return h.full.GetAppropriateAPI().ChainHead(ctx)
	})
	cancel()
	return head, err
}

func (h *HeadSub) reListenInNonChan(ctx context.Context) (<-chan []*api.HeadChange, context.CancelFunc, error) {
	head, err := h.chainHead(ctx)
	if err != nil {
		return nil, nil, err
	}

	ch := make(chan []*api.HeadChange, 16)
	ch <- []*api.HeadChange{
		{
			Type: store.HCCurrent,
			Val:  head,
		},
	}

	loopCtx, stop := context.WithCancel(ctx)
	go h.startChainHeadLoop(loopCtx, ch)

	return ch, stop, nil
}

func (h *HeadSub) startChainHeadLoop(ctx context.Context, ch chan []*api.HeadChange) {
	log.Warn("ChainNotify not supportted, use ChainHead instead")
	defer func() {
		log.Warn("ChainHead loop stop")
		close(ch)
	}()

	for {
		select {
		case <-ctx.Done():
			return

		case <-time.After(nonChanModeInterval):

		}

		head, err := h.chainHead(ctx)
		if err != nil {
			log.Errorf("call ChainHead: %s", err)
			return
		}

		select {
		case <-ctx.Done():
			return

		case ch <- []*api.HeadChange{{
			Type: store.HCCurrent,
			Val:  head,
		}}:

		}
	}
}

func delaySend(ctx context.Context, ch chan types.TipSetKey, tsk types.TipSetKey) {
	slog := log.With("tsk", tsk)

	select {
	case <-ctx.Done():
		slog.Debug("aborted")
		return
	case <-time.After(5 * time.Second):
	}

	select {
	case <-ctx.Done():
		slog.Debug("aborted")
	case ch <- tsk:
		slog.Debug("sent")
	}
}
