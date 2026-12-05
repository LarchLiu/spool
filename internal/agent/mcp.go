package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const applicationMCPName = "spool"

// Codex applies overrides as dotted paths. Allocate a separate name rather
// than merging into or enabling any user, project, or managed server.
func (p *agentProcess) codexApplicationMCPName(ctx context.Context, directory string) (string, error) {
	result, err := p.codexRPC(ctx, "config/read", map[string]any{"includeLayers": false, "cwd": directory})
	if err != nil {
		return "", err
	}
	config, ok := result["config"].(map[string]any)
	if !ok {
		return "", errors.New("Could not inspect Codex MCP configuration")
	}
	servers, ok := config["mcp_servers"].(map[string]any)
	if !ok && config["mcp_servers"] != nil {
		return "", errors.New("Could not inspect Codex MCP configuration")
	}
	name := applicationMCPName
	for i := 0; ; i++ {
		if _, used := servers[name]; !used {
			return name, nil
		}
		name = applicationMCPName + "_code_mode_" + strconv.Itoa(i+1)
	}
}

func requestMCP(request AgentRequest) MCPServer {
	if request.MCP == nil || request.SummaryOnly || request.NotesOnly {
		return MCPServer{}
	}
	return *request.MCP
}

func validateMCP(server MCPServer) error {
	if server == (MCPServer{}) {
		return nil
	}
	u, err := url.Parse(server.URL)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Port() == "" || u.Path != "/mcp" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || len(server.Token) != 43 {
		return errors.New("Invalid application MCP endpoint")
	}
	return nil
}

func claudeMCPConfig(server MCPServer) (string, func(), error) {
	base := os.TempDir()
	if os.Getenv("SPOOL_RUN_ROOT") == "" {
		base = filepath.Join(base, "spool-"+strconv.Itoa(os.Getuid()), "spool")
		if err := os.MkdirAll(base, 0700); err != nil {
			return "", nil, err
		}
	}
	directory, err := os.MkdirTemp(base, "agent-mcp.")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { _ = os.RemoveAll(directory) }
	// Claude merges managed, local, project and user configs. Use a separate,
	// process-specific namespace rather than replacing a same-name server.
	name := applicationMCPName + "_code_mode_" + strings.ReplaceAll(newUUID(), "-", "")
	body, err := json.Marshal(map[string]any{"mcpServers": map[string]any{name: map[string]any{"type": "http", "url": server.URL, "headers": map[string]string{"Authorization": "Bearer " + server.Token}}}})
	if err != nil {
		cleanup()
		return "", nil, err
	}
	path := filepath.Join(directory, "mcp.json")
	if err := os.WriteFile(path, body, 0600); err != nil {
		cleanup()
		return "", nil, err
	}
	return path, cleanup, nil
}
