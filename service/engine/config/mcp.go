package config

// MCPtype 定义 HTTP 类 MCP 的传输类型。
type MCPtype string

const (
	SSE             MCPtype = "sse"
	Streamable_HTTP MCPtype = "streamable_http"
)

// HttpMCP 定义 HTTP 传输的 MCP server 配置。
type HttpMCP struct {
	Enabled     bool
	Name        string // 决定工具前缀 {Name}_{toolName}，多个 MCP server 间必须唯一
	Type        MCPtype
	Endpoint    string
	Headers     map[string]string
	Description string
	Timeout     int // 单次工具调用超时（秒），<=0 时使用默认超时
}

// StdinMCP 定义 stdio 传输的 MCP server 配置，全局共享单一子进程实例。
type StdinMCP struct {
	Enabled     bool
	Name        string // 决定工具前缀 {Name}_{toolName}，多个 MCP server 间必须唯一
	Command     string
	Args        []string
	Description string
	Timeout     int // 同 HttpMCP.Timeout
}
