// 排水状态管理，配合部署脚本实现平滑切流和回滚。
package state

import "sync/atomic"

var (
	draining             atomic.Bool
	rejectingNewRequests atomic.Bool
	activeRequests       atomic.Int64
)

// 业务请求进入 DrainGuard 后加一。atomic 避免每个请求都抢 mutex。
func IncActiveRequests() { activeRequests.Add(1) }

// // 业务请求结束后减一；异常顺序下保持非负，不做无条件归零。
func DecActiveRequests() {
	for {
		v := activeRequests.Load()
		if v <= 0 {
			return
		}
		if activeRequests.CompareAndSwap(v, v-1) {
			return
		}
	}
}

// 给健康检查详情和部署脚本读取当前在途请求数。
func GetActiveRequests() int64 { return activeRequests.Load() }

// 表示负载均衡已摘流。现在只由 StartRejectNew 与拒绝新请求同时置位，
// 保留该状态是为了兼容 /health/detail 的 draining 字段和部署工具的摘流判断。
func IsTrafficShift() bool { return draining.Load() }

// 表示业务入口已经开始拒绝新请求。
func IsRejecting() bool { return rejectingNewRequests.Load() }

// 部署工具确认流量已切走后调用：同时摘流并拒绝落到旧实例的新请求，只等待存量请求结束。
func StartRejectNew() { draining.Store(true); rejectingNewRequests.Store(true) }

// 手动恢复或回滚时清空排水状态，让实例重新对外提供服务。
func Resume() { draining.Store(false); rejectingNewRequests.Store(false) }
