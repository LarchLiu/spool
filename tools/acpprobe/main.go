// acpprobe 使用生产 ACP profile／进程管理，只握手和准备会话，不发送模型输入。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"time"

	"spool/internal/agent"
	chatmodel "spool/internal/model"
	"spool/sdk/acp"
)

type report struct {
	Status    string                `json:"status"`
	Protocol  int                   `json:"protocol_version,omitempty"`
	Agent     acp.Implementation    `json:"agent"`
	Load      bool                  `json:"load"`
	Resume    bool                  `json:"resume"`
	HTTPMCP   bool                  `json:"http_mcp"`
	ErrorCode *int                  `json:"error_code,omitempty"`
	State     *chatmodel.AgentState `json:"state,omitempty"`
}

func owned(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != "." && rel != ".." && !filepath.IsAbs(rel) && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func main() {
	binary := flag.String("binary", "", "agy 可执行文件绝对路径")
	timeout := flag.Duration("timeout", 20*time.Second, "每个协议步骤的等待上限")
	flag.Parse()
	result := report{Status: "failed"}
	defer func() { _ = json.NewEncoder(os.Stdout).Encode(result) }()
	root := os.Getenv("SPOOL_RUN_ROOT")
	if root == "" || !filepath.IsAbs(root) || !filepath.IsAbs(*binary) || !owned(os.Getenv("HOME"), root) || !owned(os.Getenv("SPOOL_HOME"), root) {
		result.Status = "isolation_required"
		return
	}
	cwd := filepath.Join(root, "acp-probe", "workspace")
	if os.MkdirAll(cwd, 0700) != nil {
		return
	}
	profile := agent.AntigravityProfile(*binary)
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	initialized, err := agent.ProbeACP(ctx, profile, cwd)
	cancel()
	if err != nil {
		setError(&result, err)
		return
	}
	result.Protocol = initialized.ProtocolVersion
	result.Agent = initialized.AgentInfo
	result.Load = initialized.AgentCapabilities.LoadSession
	result.Resume = initialized.AgentCapabilities.SessionCapabilities.Resume != nil
	result.HTTPMCP = initialized.AgentCapabilities.MCPCapabilities.HTTP
	runner, err := agent.NewACPRunner(profile)
	if err != nil {
		setError(&result, err)
		return
	}
	ctx, cancel = context.WithTimeout(context.Background(), *timeout)
	state, prepareErr := runner.Prepare(ctx, agent.AgentRequest{ChatID: chatmodel.NewID(), Backend: profile.Backend, WorkingDirectory: cwd})
	cancel()
	closeErr := runner.Close()
	if closeErr != nil {
		result.Status = "cleanup_unverified"
		return
	}
	if prepareErr != nil {
		setError(&result, prepareErr)
		return
	}
	result.Status = "prepared_without_prompt"
	result.State = agent.PublicAgentState(state)
}

func setError(result *report, err error) {
	if agent.IsACPAuthenticationError(err) {
		result.Status = "authentication_required"
	}
	var rpc *acp.RPCError
	if errors.As(err, &rpc) {
		code := rpc.Code
		result.ErrorCode = &code
	}
	// 不输出错误消息／stderr；其中可能包含账号、主机路径或 Agent 私密诊断。
}
