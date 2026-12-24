package cliex

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// ErrRPCStall 表示一次节点 RPC 在限定时间内没有任何返回，本次调用已被放弃。
var ErrRPCStall = errors.New("node rpc stalled")

type callResult[T any] struct {
	val T
	err error
}

// CallAbandon 执行一次节点 RPC，超过 timeout 仍未返回即放弃等待并返回 ErrRPCStall。
//
// 不能只给 ctx 加 deadline：go-jsonrpc 的 websocket client 在 ctx 结束后只是补发一条取消请求，
// 随后继续等响应；断线重连时响应若已丢失，调用会永久挂起（2026-12-24 主网 statebell 停摆 14 小时）。
// 因此调用放在独立 goroutine 里，卡死时调用方先走。被放弃的 goroutine 可能残留，数量以卡死次数为界。
//
// fn 收到的 ctx 在放弃时会被取消；成功返回时不取消——ChainNotify 的订阅寿命跟随它，
// 由返回的 cancel 交给调用方管理。迟到的结果会被丢弃（其 ctx 已取消，服务端会关闭订阅）。
func CallAbandon[T any](ctx context.Context, timeout time.Duration, fn func(context.Context) (T, error)) (T, context.CancelFunc, error) {
	var zero T

	callCtx, cancel := context.WithCancel(ctx)
	done := make(chan callResult[T], 1) // 缓冲 1：迟到的结果不会阻塞残留 goroutine
	go func() {
		val, err := fn(callCtx)
		done <- callResult[T]{val: val, err: err}
	}()

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case r := <-done:
		if r.err != nil {
			cancel()
			return zero, func() {}, r.err
		}
		return r.val, cancel, nil
	case <-ctx.Done():
		cancel()
		return zero, func() {}, ctx.Err()
	case <-timer.C:
		cancel()
		return zero, func() {}, fmt.Errorf("%w: no response after %s", ErrRPCStall, timeout)
	}
}

// CallRetryStall 用于幂等的只读 RPC：卡死则放弃并重发，直到成功、节点明确返回错误或 ctx 结束。
//
// 只对「卡死」重发；节点明确返回的错误原样上抛，不改变既有错误语义。总时长由调用方 ctx 决定
// （抽取作业本来就有 StateJobTimeout / TipSetJobTimeout），所以这里不设次数上限，
// 避免把瞬时卡顿变成上层可能吞掉的读失败。
func CallRetryStall[T any](ctx context.Context, timeout time.Duration, what string, fn func(context.Context) (T, error)) (T, error) {
	for attempt := 1; ; attempt++ {
		val, cancel, err := CallAbandon(ctx, timeout, fn)
		cancel()
		if !errors.Is(err, ErrRPCStall) {
			return val, err
		}
		log.Warnw("node rpc stalled, abandon and resend", "what", what, "attempt", attempt, "timeout", timeout.String())
	}
}
