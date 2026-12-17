package autodb

import (
	"context"
	"errors"
)

// 检查已配置的全部渠道，复用连接池，所有探测共享调用方的超时。
func CheckReady(ctx context.Context) error {
	channels := ConfiguredChannels()
	if len(channels) == 0 {
		return errors.New("数据库未初始化")
	}
	for _, channel := range channels {
		ch := WithChannel(ctx, channel)
		db, err := DB(ch)
		if err != nil {
			return err
		}
		sqlDB, err := db.DB()
		if err != nil {
			return err
		}
		if err := sqlDB.PingContext(ch); err != nil {
			return err
		}
		rc, err := Redis(ch)
		if err != nil {
			return err
		}
		if err := rc.Ping(ch).Err(); err != nil {
			return err
		}
	}
	return ctx.Err()
}
