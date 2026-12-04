package service

import (
	"context"
	"fmt"

	"app/dao"
	"app/dao/model"
	"app/define"
	"app/state"
)

// UpdateRes 在同一个事务里批量增减用户资源。
//
// 支持 Type 1..5；Type 8 返回「暂不支持」，未知类型返回「未知资源类型」。
// 同类型会先累加成一条，净变化为 0 的条目会被丢弃。
//
// extra 是在同一事务内追加执行的操作（例如修改 user_data），
// 在资源更新之后执行，失败时与资源变更一起回滚。
//
// 返回 map：
//   - "changes": []define.ResItem 合并后的净变化（Id 留空）
//   - "res":     *model.UserRes   更新后的资源快照（没有资源变更时不返回）
func UpdateRes(ctx context.Context, uid int64, items []define.ResItem, reason string, extra ...func(ctx context.Context) error) (map[string]any, error) {
	changes, err := mergeResItems(items)
	if err != nil {
		return nil, err
	}
	// 既没有资源变化、也没有额外操作，才短路。
	if len(changes) == 0 && len(extra) == 0 {
		return map[string]any{"changes": []define.ResItem{}}, nil
	}

	// Redis 锁放在事务外：锁失败直接返回，不应该先占用数据库行锁。
	lockKey := fmt.Sprintf("update_res:%d", uid)
	token, err := state.Lock(ctx, lockKey)
	if err != nil {
		return nil, err
	}
	defer func() { _ = state.Unlock(ctx, lockKey, token) }()

	// 每条流水的 before/after 在更新的同一个 case 里算好，事务提交后统一写。
	type traceEntry struct {
		before, after int64
		name          string
	}
	var (
		traces []traceEntry
		// 后续新增更新表往后追加
		res *model.UserRes
	)
	loaded := false
	err = dao.WithTx(ctx, func(txCtx context.Context) error {
		// 看到 user_res 类型的 Type 才加载这张表，且只加载一次。
		ensureRes := func() error {
			if loaded {
				return nil
			}
			var e error
			res, e = dao.GetUserRes(txCtx, uid)
			if e != nil {
				return e
			}
			if res == nil {
				return fmt.Errorf("用户资源不存在")
			}
			loaded = true
			return nil
		}
		// ensureOther...

		for _, it := range changes {
			switch it.Type {
			case 1: // 钻石
				if e := ensureRes(); e != nil {
					return e
				}
				before := res.Diamond
				if e := dao.IncrUserResField(txCtx, uid, dao.UserResFieldDiamond, it.Count); e != nil {
					return fmt.Errorf("钻石: %w", e)
				}
				res.Diamond += it.Count
				traces = append(traces, traceEntry{before, res.Diamond, "钻石"})
			case 2: // 金币
				if e := ensureRes(); e != nil {
					return e
				}
				before := res.Gold
				if e := dao.IncrUserResField(txCtx, uid, dao.UserResFieldGold, it.Count); e != nil {
					return fmt.Errorf("金币: %w", e)
				}
				res.Gold += it.Count
				traces = append(traces, traceEntry{before, res.Gold, "金币"})
			case 3: // 经验
				if e := ensureRes(); e != nil {
					return e
				}
				before := res.Exp
				if e := dao.IncrUserResField(txCtx, uid, dao.UserResFieldExp, it.Count); e != nil {
					return fmt.Errorf("经验: %w", e)
				}
				res.Exp += it.Count
				traces = append(traces, traceEntry{before, res.Exp, "经验"})
			case 4: // 体力
				if e := ensureRes(); e != nil {
					return e
				}
				before := res.Tili
				if e := dao.IncrUserResField(txCtx, uid, dao.UserResFieldTili, it.Count); e != nil {
					return fmt.Errorf("体力: %w", e)
				}
				res.Tili += it.Count
				traces = append(traces, traceEntry{before, res.Tili, "体力"})
			case 5: // 星星
				if e := ensureRes(); e != nil {
					return e
				}
				before := res.Star
				if e := dao.IncrUserResField(txCtx, uid, dao.UserResFieldStar, it.Count); e != nil {
					return fmt.Errorf("星星: %w", e)
				}
				res.Star += it.Count
				traces = append(traces, traceEntry{before, res.Star, "星星"})
			default:
				return fmt.Errorf("未知资源类型: %d", it.Type)
			}
		}

		// 调用方追加的同事务操作，例如写 user_data。
		for _, fn := range extra {
			if e := fn(txCtx); e != nil {
				return e
			}
		}
		return nil
	})
	if err != nil {
		LogMsg(ctx, uid, fmt.Sprintf("更新资源失败 %s %v", reason, err))
		return nil, err
	}

	// 事务提交成功后再写流水，避免回滚了却留下记录。
	for _, t := range traces {
		TraceRes(ctx, uid, t.before, t.after, t.name, reason)
	}

	out := map[string]any{"changes": changes}
	if res != nil {
		out["res"] = res
	}
	return out, nil
}

// mergeResItems 校验类型、按 (Type, Id) 累加同一资源、过滤零变更。
func mergeResItems(items []define.ResItem) ([]define.ResItem, error) {
	type key struct {
		typ int
		id  int
	}
	merged := make([]define.ResItem, 0, len(items))
	index := make(map[key]int, len(items))
	for _, it := range items {
		switch it.Type {
		case 1, 2, 3, 4, 5: // 钻石/金币/经验/体力/星星
		case 8: // 其它资源，暂不支持
			return nil, fmt.Errorf("暂不支持该资源类型: %d", it.Type)
		default:
			return nil, fmt.Errorf("未知资源类型: %d", it.Type)
		}
		if it.Count == 0 {
			continue
		}
		k := key{typ: it.Type, id: it.Id}
		if i, ok := index[k]; ok {
			merged[i].Count += it.Count
		} else {
			index[k] = len(merged)
			merged = append(merged, it)
		}
	}
	out := merged[:0]
	for _, it := range merged {
		if it.Count != 0 {
			out = append(out, it)
		}
	}
	return out, nil
}
