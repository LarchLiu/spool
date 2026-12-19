package agent

import "context"

func (p *agentProcess) codexPlan(ctx context.Context, request AgentRequest) error {
	model := request.Model
	if model == "" {
		model = p.model
	}
	settings := map[string]any{
		"threadId": p.sessionID,
		"collaborationMode": map[string]any{
			"mode":     "plan",
			"settings": map[string]any{"model": model, "reasoning_effort": nil, "developer_instructions": nil},
		},
	}
	planningEpoch := p.codexPlanningEpoch
	_, err := p.codexRPC(ctx, "thread/settings/update", settings)
	// RPC 仅确认本次设置；等待期间的后续原生通知拥有更新的状态。
	if err == nil && p.codexPlanningEpoch == planningEpoch {
		p.codexPlanning = true
		request.setHostPlanning(true)
	}
	return err
}
