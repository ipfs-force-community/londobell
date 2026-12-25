package adapter

import (
	"context"
	"fmt"
	"net/http"

	"github.com/filecoin-project/go-address"
	"github.com/filecoin-project/go-state-types/abi"
	"github.com/filecoin-project/lotus/build/buildconstants"
	"github.com/filecoin-project/lotus/chain/actors/builtin"
	"github.com/filecoin-project/lotus/chain/actors/builtin/cron"
	"github.com/filecoin-project/lotus/chain/consensus"
	"github.com/filecoin-project/lotus/chain/rand"
	"github.com/filecoin-project/lotus/chain/stmgr"
	"github.com/filecoin-project/lotus/chain/types"
	"github.com/filecoin-project/lotus/chain/vm"
	"github.com/gin-gonic/gin"
	"github.com/ipfs/go-cid"

	"github.com/ipfs-force-community/londobell/cmd/londobell-api/fullnode"
	"github.com/ipfs-force-community/londobell/cmd/londobell-api/model"
	"github.com/ipfs-force-community/londobell/cmd/londobell-api/util"
)

func GetPreCommitDepositToBurnInfo(c *gin.Context) {
	alog := log.With("method", "GetPreCommitDepositToBurnInfo")
	req := model.PreCommitDepositToBurnReq{}
	res := model.CommonRes{Code: model.Success}
	err := c.BindJSON(&req)
	if err != nil {
		alog.Error(err)
		util.ReturnOnErr(c, err)
		return
	}

	ctx, cancel := context.WithCancel(c.Request.Context())
	defer cancel()

	var (
		pstate           cid.Cid
		vmCron           vm.Interface
		allMiners        []address.Address
		depositToBurnRes []model.PreCommitDepositToBurnRes
		baseFee          abi.TokenAmount
		parentTs         *types.TipSet
	)

	if req.Epoch == 0 {
		err = fmt.Errorf("epoch must be specified")
		alog.Error(err)
		util.ReturnOnErr(c, err)
		return
	}

	curEpoch := abi.ChainEpoch(req.Epoch)
	curTs, err := fullnode.Components.Full.GetAppropriateAPI().ChainGetTipSetByHeight(ctx, curEpoch, types.EmptyTSK)
	if err != nil {
		alog.Error(err)
		util.ReturnOnErr(c, err)
		return
	}

	sm, ok := fullnode.Components.SM.(*stmgr.StateManager)
	if !ok {
		err = fmt.Errorf("Components.SM is not *stmgr.StateManager type")
		alog.Error(err)
		util.ReturnOnErr(c, err)
		return
	}

	r := rand.NewStateRand(sm.ChainStore(), curTs.Cids(), sm.Beacon(), sm.GetNetworkVersion)
	makeVMWithBaseStateAndEpoch := func(base cid.Cid, e abi.ChainEpoch) (vm.Interface, error) {
		vmopt := &vm.VMOpts{
			StateBase:      base,
			Epoch:          e,
			Rand:           r,
			Bstore:         sm.ChainStore().StateBlockstore(),
			Actors:         consensus.NewActorRegistry(),
			Syscalls:       sm.Syscalls,
			CircSupplyCalc: sm.GetVMCirculatingSupply,
			NetworkVersion: sm.GetNetworkVersion(ctx, e),
			BaseFee:        baseFee,
			LookbackState:  stmgr.LookbackStateGetterForTipset(sm, curTs),
		}

		return sm.VMConstructor()(ctx, vmopt)
	}

	runCron := func(vmCron vm.Interface, epoch abi.ChainEpoch) error {
		cronMsg := &types.Message{
			To:         cron.Address,
			From:       builtin.SystemActorAddr,
			Nonce:      uint64(epoch),
			Value:      types.NewInt(0),
			GasFeeCap:  types.NewInt(0),
			GasPremium: types.NewInt(0),
			GasLimit:   buildconstants.BlockGasLimit * 10000, // Make super sure this is never too little
			Method:     cron.Methods.EpochTick,
			Params:     nil,
		}
		log.Infof("(sm *StateManager) ApplyBlocks runCron begin, height: %v", epoch)

		ret, err := vmCron.ApplySystemImplicitMessage(ctx, cronMsg)

		log.Infof("(sm *StateManager) ApplyBlocks runCron end, height: %v", epoch)

		if err != nil {
			return fmt.Errorf("running cron: %w", err)
		}

		if ret.ExitCode != 0 {
			return fmt.Errorf("cron exit was non-zero: %d", ret.ExitCode)
		}

		return nil
	}

	// curEpoch is null round
	if curTs.Height() < curEpoch {
		var msgs []*types.Message
		pstate, _, err = stmgr.ComputeState(ctx, sm, curTs.Height(), msgs, curTs)
		if err != nil {
			alog.Error(err)
			util.ReturnOnErr(c, err)
			return
		}

		parentTs = curTs
		baseFee, err = fullnode.Components.CS.ComputeBaseFee(ctx, curTs)
		if err != nil {
			alog.Error(err)
			util.ReturnOnErr(c, err)
			return
		}

		log.Infof("state at height %v is %v", curTs.Height(), pstate)
	} else {
		pstate = curTs.Blocks()[0].ParentStateRoot
		parentTs, err = fullnode.Components.CS.LoadTipSet(ctx, curTs.Parents())
		if err != nil {
			alog.Error(err)
			util.ReturnOnErr(c, err)
			return
		}
		baseFee = curTs.Blocks()[0].ParentBaseFee

		log.Infof("state at height %v is %v", parentTs.Height(), pstate)
	}

	// run cron for null rounds
	for i := parentTs.Height(); i < curEpoch; i++ {
		if i > parentTs.Height() {
			vmCron, err = makeVMWithBaseStateAndEpoch(pstate, i)
			if err != nil {
				alog.Error(err)
				util.ReturnOnErr(c, err)
				return
			}

			if err = runCron(vmCron, i); err != nil {
				alog.Error(err)
				util.ReturnOnErr(c, err)
				return
			}
			pstate, err = vmCron.Flush(ctx)
			if err != nil {
				alog.Error(err)
				util.ReturnOnErr(c, err)
				return
			}
		}

		pstate, err = sm.HandleStateForks(ctx, pstate, i, nil, curTs)
		if err != nil {
			alog.Error(err)
			util.ReturnOnErr(c, err)
			return
		}
		log.Infof("state at height %v is %v", i, pstate)
	}

	parentSt, err := sm.StateTree(pstate)
	if err != nil {
		alog.Error(err)
		util.ReturnOnErr(c, err)
		return
	}

	stor := sm.ChainStore().ActorStore(ctx)

	for _, addr := range req.Miners {
		miner, err := address.NewFromString(addr)
		if err != nil {
			alog.Error(err)
			util.ReturnOnErr(c, err)
			return
		}
		allMiners = append(allMiners, miner)
	}

	// todo: 限制allMiners数量
	for _, miner := range allMiners {
		mact, err := parentSt.GetActor(miner)
		if err != nil {
			alog.Error(err)
			util.ReturnOnErr(c, err)
			return
		}

		depositToBurn, err := getDepositToBurnByCode(ctx, mact, stor, curEpoch)
		if err != nil {
			alog.Error(err)
			util.ReturnOnErr(c, err)
			return
		}
		if depositToBurn.IsZero() {
			continue
		}
		depositToBurnRes = append(depositToBurnRes, model.PreCommitDepositToBurnRes{Miner: miner, Epoch: curEpoch, DepositToBurn: depositToBurn})
	}

	res.Data = depositToBurnRes
	c.JSON(http.StatusOK, res)
}
