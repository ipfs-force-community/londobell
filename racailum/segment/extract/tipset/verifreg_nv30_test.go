package tipset

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/filecoin-project/go-address"
	"github.com/filecoin-project/go-state-types/actors"
	"github.com/filecoin-project/lotus/chain/types"
	"github.com/filecoin-project/lotus/chain/types/mock"
	"github.com/stretchr/testify/require"

	"github.com/ipfs-force-community/londobell/common"
	"github.com/ipfs-force-community/londobell/racailum/segment/extract"
)

// verifregDAL 只实现 LoadActor；其它方法走到就 panic，正好说明用例不该碰它们。
type verifregDAL struct {
	common.DAL
	calls int
	err   error
}

func (d *verifregDAL) LoadActor(context.Context, address.Address, *types.TipSet) (*types.Actor, error) {
	d.calls++
	return nil, d.err
}

// NV30（FIP-0122）删除 f06 之后，提取链路不能因为加载不到 verifreg 而整体失败。
func TestLoadVerifregOrNilToleratesRemovedActor(t *testing.T) {
	ts := mock.TipSet(mock.MkBlock(nil, 1, 1))

	t.Run("v20 起根本不去查 f06", func(t *testing.T) {
		dal := &verifregDAL{err: errors.New("must not be called")}
		st, err := loadVerifregOrNil(&extract.Ctx{C: context.Background(), D: dal}, actors.Version20, ts)
		require.NoError(t, err)
		require.Nil(t, st)
		require.Zero(t, dal.calls)
	})

	// 升级边界：消息还是 v19，但 child 状态已经是迁移后的，f06 不在了。
	notFound := map[string]error{
		"原始哨兵错误":     types.ErrActorNotFound,
		"用 %w 包过":    fmt.Errorf("load actor: %w", types.ErrActorNotFound),
		"经 RPC 只剩文本": errors.New("resolution lookup failed (f06): " + types.ErrActorNotFound.Error()),
	}
	for name, lerr := range notFound {
		t.Run("v19 边界 not found："+name, func(t *testing.T) {
			dal := &verifregDAL{err: lerr}
			st, err := loadVerifregOrNil(&extract.Ctx{C: context.Background(), D: dal}, actors.Version19, ts)
			require.NoError(t, err)
			require.Nil(t, st)
			require.Equal(t, 1, dal.calls)
		})
	}

	t.Run("其它错误照常上抛", func(t *testing.T) {
		dal := &verifregDAL{err: errors.New("connection reset by peer")}
		st, err := loadVerifregOrNil(&extract.Ctx{C: context.Background(), D: dal}, actors.Version19, ts)
		require.Error(t, err)
		require.Nil(t, st)
	})
}
