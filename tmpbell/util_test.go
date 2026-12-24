package tmpbell

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/filecoin-project/lotus/api/v0api"
	"github.com/filecoin-project/lotus/chain/types"
)

type stallNode struct {
	v0api.FullNodeStruct
	calls atomic.Int32
}

func (n *stallNode) GetAppropriateAPI() v0api.FullNode { return n }

func (n *stallNode) ChainHead(context.Context) (*types.TipSet, error) {
	if n.calls.Add(1) == 1 {
		select {} // 响应丢失：无视 ctx，永不返回
	}
	return &types.TipSet{}, nil
}

// 主循环的 ctx 没有 deadline，ChainHead 丢响应后必须能自行重发。
func TestChainHeadRecoversFromLostResponse(t *testing.T) {
	old := nodeCallTimeout
	nodeCallTimeout = 20 * time.Millisecond
	defer func() { nodeCallTimeout = old }()

	n := &stallNode{}
	head, err := chainHead(context.Background(), n)
	if err != nil || head == nil || n.calls.Load() != 2 {
		t.Fatalf("head=%v err=%v calls=%d", head, err, n.calls.Load())
	}
}
