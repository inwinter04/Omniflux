package infra

import (
	"context"
	"hash/fnv"

	"github.com/jackc/pgx/v5/pgxpool"
)

// lockKey 将业务锁名固定映射为 PostgreSQL advisory lock key，避免依赖字符串锁的性能差异。
func lockKey(lockName string) int64 {
	hash := fnv.New64a()
	_, _ = hash.Write([]byte("omniflux:lock:" + lockName))
	return int64(hash.Sum64())
}

// TryWithAdvisoryLock 在一个专用连接上获取会话级 advisory lock 并执行 fn。
// 未获取锁时立即返回 acquired=false；持有锁期间即使 ctx 被取消，也要完成释放。
func TryWithAdvisoryLock(ctx context.Context, pool *pgxpool.Pool, lockName string, fn func(context.Context) error) (bool, error) {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return false, err
	}
	var acquired bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, lockKey(lockName)).Scan(&acquired); err != nil {
		conn.Release()
		return false, err
	}
	if !acquired {
		conn.Release()
		return false, nil
	}

	// 解锁和归还连接不能受调用方取消影响；fn 仍遵循传入的 ctx 生命周期。
	unlockCtx := context.WithoutCancel(ctx)
	defer func() {
		_, _ = conn.Exec(unlockCtx, `SELECT pg_advisory_unlock($1)`, lockKey(lockName))
		conn.Release()
	}()

	return true, fn(ctx)
}
