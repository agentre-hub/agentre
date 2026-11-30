// Package syncgate 是 agentred 与账号 server 之间的同步契约版本状态（规格「协议与同步版本 ›
// 同步契约」）：引擎快照、供应商租约与设备情况上报这三个受约束的请求共用一份。
//
// server 对任何一个答 426 + 30506，这个账号连接就暂停：账号快照与账号租约一样都不用，三个
// 请求也不再发。恢复只有一条路（Recheck → Commit）：一次 healthz 核对版本相同，再拉到一份
// 新快照；两步都成功，才在同一把锁里让新快照生效并解除暂停。
//
// 迟到的结果不会改错状态：
//   - 状态属于一个账号连接（state.AccountConnection）。登出、换账号、换 server 或重新登录
//     都是另一个连接，从零开始；旧连接上的应答一概不算。
//   - 同一个连接上，426 总是算数。能解除暂停的只有一次核对，而且它必须在最近一次「不一致」
//     到达**之后**才发出：先发出、后到的「相同」可能是更早的 server 答的。
//   - 连不上、非 426 的失败既不解除暂停，也不会开始暂停。
package syncgate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/daemon/state"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

// ErrSuperseded 是一次请求的结果已经不算数：发出之后账号连接换了，或者中间暂停过。
var ErrSuperseded = errors.New("the account connection changed during the request")

// HTTPDoer is the narrow HTTP seam of a gated request.
type HTTPDoer interface {
	Do(*http.Request) (*http.Response, error)
}

// Gate 是一份账号连接的版本状态。零值不可用，用 New。
//
// 锁的次序：Gate 的锁在外，state、快照与租约各自的锁在内（见 Commit）。持有那些锁时不能
// 调 Gate。
type Gate struct {
	connection func() state.AccountConnection

	mu sync.Mutex
	// owner 是下面这些字段所属的账号连接。
	owner state.AccountConnection
	// epoch 在换连接、开始暂停、解除暂停时各加一：某一段里拿到的账号数据只在那一段里能用。
	epoch uint64
	// clock 给「核对发出」与「不一致到达」排先后。
	clock      uint64
	mismatch   *syncwire.VersionMismatch
	mismatchAt uint64
}

// New 构造一份状态。connection 每次现问；nil 表示只有一个固定的连接。
func New(connection func() state.AccountConnection) *Gate {
	if connection == nil {
		connection = func() state.AccountConnection { return state.AccountConnection{} }
	}
	return &Gate{connection: connection, owner: connection(), epoch: 1}
}

// Request 是一次受约束的请求从发出到落地的凭条。要在取 server 地址与凭据**之前**拿：
// 之后换了账号连接，它的应答就一概不算。
type Request struct {
	owner state.AccountConnection
	epoch uint64
	// checkedAt 是这次核对发出时的 clock；不是来自 Recheck 的凭条恒为 0，比任何一次
	// 「不一致」都早，所以解除不了暂停。
	checkedAt uint64
}

// Epoch 是发出这个请求时的那一段（见 Gate.Current）。
func (r Request) Epoch() uint64 { return r.epoch }

func (g *Gate) syncLocked() {
	if owner := g.connection(); owner != g.owner {
		g.owner, g.mismatch, g.mismatchAt = owner, nil, 0
		g.epoch++
	}
}

func (g *Gate) pausedLocked() error {
	if g.mismatch == nil {
		return nil
	}
	return &syncwire.VersionMismatchError{VersionMismatch: *g.mismatch}
}

// Current 交回此刻的段号；暂停时 err 是 *syncwire.VersionMismatchError。账号数据与账号租约
// 只有段号相同且没有暂停时才能用。
func (g *Gate) Current() (epoch uint64, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.syncLocked()
	return g.epoch, g.pausedLocked()
}

// Epoch 只要段号。
func (g *Gate) Epoch() uint64 {
	epoch, _ := g.Current()
	return epoch
}

// Refusal 是暂停时交给调用方的稳定错误（rpcerror.CodeSyncVersionMismatch）；没有暂停是 nil。
func (g *Gate) Refusal() error {
	_, err := g.Current()
	return RPCError(err)
}

// Begin 准备一次受约束的请求。暂停时返回 *syncwire.VersionMismatchError，这个请求不该发。
func (g *Gate) Begin() (Request, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.syncLocked()
	return Request{owner: g.owner, epoch: g.epoch}, g.pausedLocked()
}

// Response 是读完了的应答：状态与整份响应体。
type Response struct {
	StatusCode int
	Status     string
	Body       []byte
}

// Do 发出一次受约束的请求：带上版本头（加这个头的只有这一处）、读完应答并认出版本不一致。
// 只有 HTTP 426 加业务码 30506 才算；别的 426、读不出来的应答照普通应答交回。
func (g *Gate) Do(client HTTPDoer, request Request, req *http.Request, maxBytes int64) (Response, error) {
	req.Header.Set(syncwire.HeaderContractVersion, syncwire.ContractVersion)
	resp, err := client.Do(req)
	if err != nil {
		return Response{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
	if err != nil {
		return Response{}, fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode == http.StatusUpgradeRequired {
		var envelope struct {
			Code int                      `json:"code"`
			Data syncwire.VersionMismatch `json:"data"`
		}
		if json.NewDecoder(bytes.NewReader(body)).Decode(&envelope) == nil && envelope.Code == syncwire.CodeVersionMismatch {
			return Response{}, g.pause(req.Context(), request, envelope.Data.ServerVersion)
		}
	}
	return Response{StatusCode: resp.StatusCode, Status: resp.Status, Body: body}, nil
}

// Recheck 在暂停时核对一次 server 的版本。相同时交回用来拉新快照的凭条，此刻**仍然暂停**，
// 到那份快照 Commit 才解除；不同时更新两端版本并返回 *syncwire.VersionMismatchError。
// request 是 Begin 给的：凭条沿用它的账号连接（地址与凭据是按那个连接取的），不重新认。
func (g *Gate) Recheck(ctx context.Context, request Request, check func(context.Context) error) (Request, error) {
	g.mu.Lock()
	g.clock++
	request.checkedAt = g.clock
	g.mu.Unlock()

	err := check(ctx)
	var mismatch *syncwire.VersionMismatchError
	if errors.As(err, &mismatch) {
		return Request{}, g.pause(ctx, request, mismatch.ServerVersion)
	}
	return request, err
}

// pause 记下一次「版本不一致」并返回带两端版本的错误。本机版本只取自己的常量，不信应答里
// 回显的那个。日志只在开始暂停或版本变化时记一次。
func (g *Gate) pause(ctx context.Context, request Request, serverVersion string) error {
	mismatch := syncwire.VersionMismatch{ServerVersion: serverVersion, ClientVersion: syncwire.ContractVersion}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.syncLocked()
	if request.owner != g.owner {
		return ErrSuperseded
	}
	g.clock++
	g.mismatchAt = g.clock
	if g.mismatch == nil {
		g.epoch++
	}
	if g.mismatch == nil || *g.mismatch != mismatch {
		g.mismatch = &mismatch
		logger.Ctx(ctx).Warn("syncgate.Gate: agentred and the account server use different sync versions; account data and leases are paused",
			zap.String("serverSyncVersion", mismatch.ServerVersion),
			zap.String("agentredSyncVersion", mismatch.ClientVersion))
	}
	return g.pausedLocked()
}

// Commit 在这次请求仍然算数时执行 apply，交给它结果所属的段号；apply 与判断在同一把锁里，
// 中间插不进暂停。账号连接归 state 的锁管，apply 要写 state 时由那一次写入再认一遍。凭条
// 来自 Recheck、且核对之后没有再收到「不一致」时，apply 成功就一并解除暂停（recovered 为 true）。
func (g *Gate) Commit(ctx context.Context, request Request, apply func(epoch uint64) error) (recovered bool, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.syncLocked()
	if request.owner != g.owner {
		return false, ErrSuperseded
	}
	if g.mismatch == nil {
		if request.epoch != g.epoch {
			return false, ErrSuperseded
		}
		return false, apply(g.epoch)
	}
	if request.checkedAt < g.mismatchAt {
		return false, g.pausedLocked()
	}
	if err := apply(g.epoch + 1); err != nil {
		return false, err
	}
	g.epoch++
	g.mismatch = nil
	logger.Ctx(ctx).Info("syncgate.Gate: sync versions match again; account data and leases resumed",
		zap.String("syncVersion", syncwire.ContractVersion))
	return true, nil
}

// RPCError 把错误链里的版本不一致换成过线的稳定错误；没有就是 nil。
func RPCError(err error) error {
	var mismatch *syncwire.VersionMismatchError
	if errors.As(err, &mismatch) {
		return rpcerror.SyncVersionMismatch(mismatch.ServerVersion, mismatch.ClientVersion)
	}
	return nil
}

// Find 查一份可能来自账号的数据。查不到时，只要查之前或之后处在暂停里就报暂停：查的同时
// 开始或解除暂停，不能被当成「没有这份数据」。refusal 可以是 nil。
func Find[T any](refusal func() error, get func() (T, bool)) (value T, found bool, err error) {
	if refusal == nil {
		value, found = get()
		return value, found, nil
	}
	before := refusal()
	if value, found = get(); found {
		return value, true, nil
	}
	if before == nil {
		before = refusal()
	}
	return value, false, before
}
