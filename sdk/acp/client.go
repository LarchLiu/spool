package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
)

type pendingSessionUpdate struct {
	update  SessionUpdate
	ctx     context.Context
	request Request
	notify  func(context.Context, Request) error
}

// Client 的配置和初始化字段由调用方串行访问；Connection 自身可并发使用。
type Client struct {
	Connection *Connection
	// ClientInfo 在 Initialize 前设置；空 Name／Version 使用通用 SDK 身份。
	ClientInfo        Implementation
	Capabilities      ClientCapabilities
	InitializeResult  InitializeResult
	Registry          *SessionRegistry
	Unstable          *UnstableClient
	notificationSetup bool
	stateMu           sync.Mutex
	updateMu          sync.Mutex
	creatingSession   bool
	pendingUpdates    []pendingSessionUpdate
	pendingBytes      int
	auth              *AuthStatusResult
}

func (c *Client) Initialize(ctx context.Context) error {
	if c.Capabilities.Subagents != nil && (c.Registry == nil || !c.notificationSetup) {
		return errors.New("ACP subagents require a registry and notification handler")
	}
	if c.Capabilities.Session != nil {
		s := c.Capabilities.Session
		if s.UnstableCursors != nil && (c.Unstable == nil || c.Unstable.Client != c || !c.notificationSetup) {
			return errors.New("ACP cursors require an explicit unstable handler")
		}
		if s.UnstableRewind != nil && (s.UnstableCursors == nil || c.Unstable == nil || c.Unstable.History == nil) {
			return errors.New("ACP rewind requires cursors and a history coordinator")
		}
	}
	info := c.ClientInfo
	if info.Name == "" {
		info.Name = "acp-go-client"
	}
	if info.Version == "" {
		info.Version = SDKVersion
	}
	params := InitializeParams{ProtocolVersion: ProtocolVersion, ClientInfo: info, ClientCapabilities: c.Capabilities}
	var result InitializeResult
	if err := c.Connection.Call(ctx, "initialize", params, &result); err != nil {
		return err
	}
	if result.ProtocolVersion != ProtocolVersion {
		return fmt.Errorf("unsupported ACP protocol version: %d", result.ProtocolVersion)
	}
	c.InitializeResult = result
	return nil
}

func ValidSessionID(id string) bool { return len(id) > 0 && len(id) <= 4096 }

func (c *Client) validateMCPServers(servers []MCPServer) error {
	for _, server := range servers {
		if err := server.validate(); err != nil {
			return err
		}
		switch server.Type {
		case "http":
			if !c.InitializeResult.AgentCapabilities.MCPCapabilities.HTTP {
				return errors.New("ACP agent does not support HTTP MCP")
			}
		case "sse":
			if !c.InitializeResult.AgentCapabilities.MCPCapabilities.SSE {
				return errors.New("ACP agent does not support SSE MCP")
			}
		}
	}
	return nil
}

func (c *Client) NewSession(ctx context.Context, cwd string, servers []MCPServer) (result NewSessionResult, err error) {
	if err := c.validateMCPServers(servers); err != nil {
		return result, err
	}
	if servers == nil {
		servers = []MCPServer{}
	}
	if c.Registry != nil {
		if err = c.beginNewSession(); err != nil {
			return result, err
		}
		defer c.clearNewSession()
	}
	target := any(&result)
	if c.Registry != nil {
		target = &orderedResult{target: &result, apply: func(raw json.RawMessage) error {
			var received NewSessionResult
			if json.Unmarshal(raw, &received) != nil || !ValidSessionID(received.SessionID) {
				return errors.New("invalid ACP new session result")
			}
			return c.finishNewSession(received, cwd, nil)
		}}
	}
	if err := c.Connection.Call(ctx, "session/new", NewSessionParams{CWD: cwd, MCPServers: servers}, target); err != nil {
		return result, err
	}
	if !ValidSessionID(result.SessionID) {
		return result, errors.New("ACP agent returned an invalid session ID")
	}
	return result, nil
}

func (c *Client) validatePromptBlocks(blocks []ContentBlock) error {
	if len(blocks) == 0 {
		return errors.New("ACP prompt requires at least one content block")
	}
	caps := c.InitializeResult.AgentCapabilities.PromptCapabilities
	for _, block := range blocks {
		if err := block.Validate(); err != nil {
			return err
		}
		switch block.Type {
		case "image":
			if !caps.Image {
				return errors.New("ACP agent does not support image prompt content")
			}
		case "audio":
			if !caps.Audio {
				return errors.New("ACP agent does not support audio prompt content")
			}
		case "resource":
			if !caps.EmbeddedContext {
				return errors.New("ACP agent does not support embedded resource prompt content")
			}
		}
	}
	return nil
}

func (c *Client) Prompt(ctx context.Context, session, text string) (PromptResult, error) {
	return c.PromptWithSubmission(ctx, ctx, session, text, nil)
}

func (c *Client) PromptBlocks(ctx context.Context, session string, blocks []ContentBlock) (PromptResult, error) {
	return c.PromptBlocksWithSubmission(ctx, ctx, session, blocks, nil)
}

// PromptWithSubmission 使用 submitCtx 控制写入，ctx 控制响应等待。
// submitted 在提交结算后恰好调用一次；nil 表示完整请求已写出，可随后发送 Cancel。
// 回调在调用 goroutine 中执行，不等待有序 dispatcher；回调应快速返回。
func (c *Client) PromptWithSubmission(ctx, submitCtx context.Context, session, text string, submitted func(error)) (PromptResult, error) {
	return c.PromptBlocksWithSubmission(ctx, submitCtx, session, []ContentBlock{TextBlock(text)}, submitted)
}

// PromptBlocksWithSubmission 发送多类型 ACP prompt 内容块，并在提交前校验字段与 Agent PromptCapabilities。
func (c *Client) PromptBlocksWithSubmission(ctx, submitCtx context.Context, session string, blocks []ContentBlock, submitted func(error)) (PromptResult, error) {
	var result PromptResult
	if err := c.checkMutation(session, "session/prompt"); err != nil {
		if submitted != nil {
			submitted(err)
		}
		return result, err
	}
	if err := c.validatePromptBlocks(blocks); err != nil {
		if submitted != nil {
			submitted(err)
		}
		return result, err
	}
	err := c.Connection.call(ctx, submitCtx, "session/prompt", PromptParams{SessionID: session,
		Prompt: blocks}, &result, submitted)
	if err == nil && result.StopReason == "" {
		err = errors.New("ACP prompt returned no stop reason")
	}
	return result, err
}

func (c *Client) Cancel(ctx context.Context, session string) error {
	if err := c.checkMutation(session, "session/cancel"); err != nil {
		return err
	}
	return c.Connection.Notify(ctx, "session/cancel", CancelParams{SessionID: session})
}
