package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

type drainDetail struct {
	Draining       bool
	Color          string
	Rejecting      bool
	ActiveRequests *int64
}

func (cfg deployment) detail(ctx context.Context, s slot) (drainDetail, error) {
	var d drainDetail
	raw, err := cfg.request(ctx, s, "/health/detail", false)
	if err != nil {
		return d, err
	}
	return parseDetail(raw, s.Color)
}

func parseDetail(raw, color string) (drainDetail, error) {
	var d drainDetail
	if err := json.Unmarshal([]byte(raw), &d); err != nil {
		return d, err
	}
	if d.Color != color || d.ActiveRequests == nil || *d.ActiveRequests < 0 {
		return d, fmt.Errorf("%s 排水状态不完整", color)
	}
	return d, nil
}

func (d drainDetail) drained() bool {
	return d.Rejecting && d.ActiveRequests != nil && *d.ActiveRequests == 0
}

func (cfg deployment) retire(ctx context.Context, s slot) error {
	if s.Abnormal != "" {
		return cfg.abnormalSlotError(s)
	}
	fmt.Printf("等待 %s 排空请求\n", s.Color)
	absent := false
	stopped := false
	err := poll(ctx, cfg.Release.DrainTimeout, time.Second, func(ctx context.Context) error {
		_, err := cfg.request(ctx, s, "/internal/control/reject-new-requests", true)
		var d drainDetail
		if err == nil {
			d, err = cfg.detail(ctx, s)
		}
		if err != nil {
			// exec 出错时使用独立的 Docker 状态查询，仅明确退出或不存在才能跳过排水。
			name := appContainerName(cfg.App.Name, s.Color)
			status, inspectErr := cfg.slotStatus(ctx, s)
			if inspectErr != nil {
				return errors.Join(err, inspectErr)
			}

			switch status {
			case "absent":
				absent = true
				return nil
			case "exited", "dead":
				stopped = true
				return nil
			default:
				return fmt.Errorf("%s 状态 %s，探测失败: %w", name, status, err)
			}
		}
		if !d.drained() {
			return fmt.Errorf("%s 拒绝新请求=%t，在途请求=%d", s.Color, d.Rejecting, *d.ActiveRequests)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("未确认 %s 排水完成，保留容器: %w", s.Color, err)
	}
	if absent {
		return nil
	}
	if stopped {
		return cfg.command(ctx, "rm", s.ID)
	}
	return cfg.remove(ctx, s)
}
