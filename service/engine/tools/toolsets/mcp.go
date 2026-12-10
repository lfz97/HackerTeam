package toolsets

import (
	"HackerTeam/service/engine/config"
	"context"
	"errors"
	"fmt"
	"time"

	"trpc.group/trpc-go/trpc-agent-go/tool"
	"trpc.group/trpc-go/trpc-agent-go/tool/mcp"
)

// defaultMCPTimeout 为单次 MCP 工具调用的默认超时，可在 yaml 中通过 timeout（秒）覆盖。
const defaultMCPTimeout = 2 * time.Minute

func mcpTimeout(seconds int) time.Duration {
	if seconds <= 0 {
		return defaultMCPTimeout
	}
	return time.Duration(seconds) * time.Second
}

// HttpMCP 构造带超时提示改写的 HTTP MCP 工具集。
func HttpMCP(cfg config.HttpMCP) tool.ToolSet {
	timeout := mcpTimeout(cfg.Timeout)
	inner := mcp.NewMCPToolSet(
		mcp.ConnectionConfig{
			Transport:   string(cfg.Type),
			ServerURL:   cfg.Endpoint,
			Timeout:     timeout,
			Headers:     cfg.Headers,
			Description: cfg.Description,
		},
		mcp.WithName(cfg.Name), // 决定工具前缀 {Name}_{toolName}，多 server 须唯一
		mcp.WithSessionReconnect(3),
	)
	return &friendlyToolSet{inner: inner, timeout: timeout}
}

// StdinMCP 构造带超时提示改写的 stdio MCP 工具集。
func StdinMCP(cfg config.StdinMCP) tool.ToolSet {
	timeout := mcpTimeout(cfg.Timeout)
	inner := mcp.NewMCPToolSet(
		mcp.ConnectionConfig{
			Transport:   "stdio",
			Command:     cfg.Command,
			Args:        cfg.Args,
			Timeout:     timeout,
			Description: cfg.Description,
		},
		mcp.WithName(cfg.Name), // 决定工具前缀 {Name}_{toolName}，多 server 须唯一
		mcp.WithSessionReconnect(3),
	)
	return &friendlyToolSet{inner: inner, timeout: timeout}
}

// friendlyToolSet 包装 MCP 工具集，为可调用工具注入超时提示改写。
type friendlyToolSet struct {
	inner   tool.ToolSet
	timeout time.Duration
}

func (t *friendlyToolSet) Tools(ctx context.Context) []tool.Tool {
	var wrapped []tool.Tool
	for _, tl := range t.inner.Tools(ctx) {
		if _, ok := tl.(tool.CallableTool); !ok {
			wrapped = append(wrapped, tl)
			continue
		}
		wrapped = append(wrapped, &friendlyTool{inner: tl, timeout: t.timeout})
	}
	return wrapped
}

func (t *friendlyToolSet) Close() error { return t.inner.Close() }
func (t *friendlyToolSet) Name() string { return t.inner.Name() }

// friendlyTool 改写 Call 超时错误，并转发 ToolMetadata 以保留并发安全等元数据。
type friendlyTool struct {
	inner   tool.Tool
	timeout time.Duration
}

func (t *friendlyTool) Declaration() *tool.Declaration { return t.inner.Declaration() }

func (t *friendlyTool) ToolMetadata() tool.ToolMetadata { return tool.MetadataOf(t.inner) }

func (t *friendlyTool) Call(ctx context.Context, jsonArgs []byte) (any, error) {
	res, err := t.inner.(tool.CallableTool).Call(ctx, jsonArgs)
	// 仅改写 DeadlineExceeded 止住模型盲目重试，不拦截 ESC 触发的 context.Canceled
	if errors.Is(err, context.DeadlineExceeded) {
		return res, fmt.Errorf(
			"MCP server call timed out after %s (context deadline exceeded); the operation did not complete. "+
				"Retrying the same call will time out again: use a narrower task, "+
				"or raise the 'timeout' field of this MCP server in hackerteam.yaml",
			t.timeout)
	}
	return res, err
}
