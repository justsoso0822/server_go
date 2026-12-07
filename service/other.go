package service

import (
	"context"
	"time"

	"app/dao"
	"app/define"
	"app/state"
	"app/tools/autodb"
	secretutil "app/tools/secret"
)

func GetResVersion(ctx context.Context, key string) (define.Obj, error) {
	if !secretutil.CheckSecret(key) {
		return define.Obj{"code": -1, "msg": "参数错误2"}, nil
	}

	rc, err := autodb.Redis(ctx)
	if err != nil {
		return nil, err
	}
	rkey := state.BuildKey(ctx, "res_version", key)

	ok, err := rc.SetNX(ctx, rkey, "1", time.Hour).Result()
	if err != nil {
		return nil, err
	}
	if !ok {
		return define.Obj{"code": -1036, "msg": "get_res_version: 不能重复调用"}, nil
	}

	ver, err := dao.GetMemConfigValue(ctx, 50)
	if err != nil {
		return nil, err
	}
	return define.Obj{"code": 0, "ver": ver}, nil
}
