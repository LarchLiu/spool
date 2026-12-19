package agent

import "sync"

// 规划限制在独立的 follow 读取器中同步，不能等待历史渲染或审批回调。
// 此锁只串行化受信原生事件与授权回调，不持有 Runner 或 Store 的锁。
type dshHostPlanning struct {
	mu         sync.Mutex
	cursor     int64
	permission bool
	plan       bool
	current    bool
	closed     bool
	notify     func(bool)
}

func newDSHHostPlanning(q AgentRequest, cursor int64, permission, plan bool) *dshHostPlanning {
	state := &dshHostPlanning{cursor: cursor, permission: permission, plan: plan, current: permission || plan, notify: q.setHostPlanning}
	state.notify(state.current)
	return state
}

func (state *dshHostPlanning) observe(incoming dshFollowIncoming) {
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.closed {
		return
	}
	frame := incoming.frame
	if incoming.err != nil {
		// 无法继续确认原生状态时只收紧，不能遗留可写授权。
		state.permission, state.plan = true, true
	} else if frame.Type == "event" {
		if !dshSafeNumber(frame.Event.Seq) || frame.Event.Seq <= state.cursor {
			state.permission, state.plan = true, true
		} else {
			state.cursor = frame.Event.Seq
			if active, ok := dshEventPlanMode(frame.Event); ok {
				state.plan = active
			} else if preset, ok := dshEventPermissionPreset(frame.Event); ok {
				state.permission = dshPermissionValueIsPlan(preset)
			}
		}
	} else {
		return
	}
	next := state.permission || state.plan
	if next != state.current {
		state.current = next
		state.notify(next)
	}
}

func (state *dshHostPlanning) close() {
	state.mu.Lock()
	state.closed = true
	state.mu.Unlock()
}
