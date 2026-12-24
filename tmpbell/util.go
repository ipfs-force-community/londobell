package tmpbell

import (
	"context"
	"time"

	"github.com/filecoin-project/go-state-types/abi"
	"github.com/filecoin-project/lotus/chain/types"

	"github.com/ipfs-force-community/londobell/common"
	"github.com/ipfs-force-community/londobell/lib/cliex"
)

// nodeCallTimeout 是单次节点 RPC 的等待上限。主循环的 ctx 没有 deadline，
// 响应一旦丢失就会永久挂起（见 cliex.CallAbandon），所以超时后放弃并重发。
// 用 var 只为单测可缩短。
var nodeCallTimeout = 30 * time.Second

func chainHead(ctx context.Context, full common.FullNodeApiGetter) (*types.TipSet, error) {
	return cliex.CallRetryStall(ctx, nodeCallTimeout, "ChainHead", func(ctx context.Context) (*types.TipSet, error) {
		return full.GetAppropriateAPI().ChainHead(ctx)
	})
}

func tipSetByHeight(ctx context.Context, full common.FullNodeApiGetter, h abi.ChainEpoch) (*types.TipSet, error) {
	return cliex.CallRetryStall(ctx, nodeCallTimeout, "ChainGetTipSetByHeight", func(ctx context.Context) (*types.TipSet, error) {
		return full.GetAppropriateAPI().ChainGetTipSetByHeight(ctx, h, types.EmptyTSK)
	})
}

func tipSetByKey(ctx context.Context, full common.FullNodeApiGetter, tsk types.TipSetKey) (*types.TipSet, error) {
	return cliex.CallRetryStall(ctx, nodeCallTimeout, "ChainGetTipSet", func(ctx context.Context) (*types.TipSet, error) {
		return full.GetAppropriateAPI().ChainGetTipSet(ctx, tsk)
	})
}

func LoadLinkedTipSet(ctx context.Context, tsKey types.TipSetKey, full common.FullNodeApiGetter) (*common.LinkedTipSet, error) {
	ts, err := tipSetByKey(ctx, full, tsKey)
	if err != nil {
		return nil, err
	}
	parent, err := tipSetByKey(ctx, full, ts.Parents())
	if err != nil {
		return nil, err
	}

	return &common.LinkedTipSet{
		TipSet: ts,
		Child:  nil,
		Parent: parent,
	}, nil
}
