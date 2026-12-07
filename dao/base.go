// Package dao provides database access helpers and query wrappers.
package dao

import (
	"context"

	"app/tools/autodb"

	"gorm.io/gorm"
)

// txKey 是事务 ctx 的私有 key：事务只通过 ctx 向下传递，不暴露 *gorm.DB。
type txKey struct{}

// WithTx 在同一个数据库事务里执行 fn。
//
// fn 拿到的 ctx 已经绑定事务，本包所有使用 ctx 的查询函数都会自动加入这条事务，
// 因此可以在一个事务里组合任意 DAO 调用（资源、玩家数据、背包……）。
//
//   - fn 返回 nil   → 提交
//   - fn 返回 error → 回滚，并把 error 原样返回
//   - fn panic      → 先回滚，再把 panic 抛出去
//
// 三条约定：
//  1. 事务内只能用 fn 传入的 ctx。用外层 ctx 调 DAO 会走连接池，不在这条事务里，回滚也回滚不到。
//  2. 这个 ctx 只在 fn 内有效。不要存起来或传给异步 goroutine，事务结束后再用会得到 sql.ErrTxDone。
//  3. 嵌套调用 WithTx 会复用当前事务，不会开启新事务。
func WithTx(ctx context.Context, fn func(ctx context.Context) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := txFromContext(ctx); ok {
		return fn(ctx)
	}
	db, err := autodb.DB(ctx)
	if err != nil {
		return err
	}
	return db.Transaction(func(tx *gorm.DB) error {
		return fn(context.WithValue(ctx, txKey{}, tx))
	})
}

func txFromContext(ctx context.Context) (*gorm.DB, bool) {
	if ctx == nil {
		return nil, false
	}
	tx, ok := ctx.Value(txKey{}).(*gorm.DB)
	return tx, ok
}

// db 优先返回 ctx 中绑定的事务，否则按渠道取连接池。
func db(ctx context.Context) (*gorm.DB, error) {
	if tx, ok := txFromContext(ctx); ok {
		return tx, nil
	}
	return autodb.DB(ctx)
}
