package config

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v2"
)

type Model struct {
	Model                       string `yaml:"model"`
	BaseURL                     string `yaml:"baseurl"`
	APIKey                      string `yaml:"apikey"`
	APIType                     string `yaml:"apitype"`
	AnthropicAuthHeaderTransfer bool   `yaml:"anthropicAuthHeaderTransfer"`
	Stream                      bool   `yaml:"stream"`
	ContextWindow               int    `yaml:"contextwindow"`
	MaxTokens                   int    `yaml:"maxtokens"` // 默认 25600
	ShowReasoning               bool   `yaml:"show_reasoning"`
	ReasoningEffort             string `yaml:"reasoning_effort"` // 思考强度档位（low/medium/high/max），留空不下发该参数
	Vision                      bool   `yaml:"vision"`           // 仅多模态模型开启：为 true 时 Operator 注册 view 工具，可读取本地图片
	HttpTimeout                 int    `yaml:"httptimeout"`
}

// ReasoningEffortPtr 未配置（空串）返回 nil：框架以指针判空决定是否下发 reasoning_effort 字段。
func (m *Model) ReasoningEffortPtr() *string {
	if m.ReasoningEffort == "" {
		return nil
	}
	return &m.ReasoningEffort
}

type User struct {
	UserID string `yaml:"userid"`
}

type Config struct {
	Model         Model         `yaml:"model"`
	User          User          `yaml:"user"`
	HttpMcp       []HttpMCP     `yaml:"http_mcp"`  // HTTP 传输 MCP server 列表
	StdinMcp      []StdinMCP    `yaml:"stdin_mcp"` // stdio 传输 MCP server 列表
	Observability Observability `yaml:"observability"`
}

// LoadConfig 读取并解析配置文件
func LoadConfig(path string) (*Config, error) {
	YamlConfig := Config{}
	yamlFile, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read config file: %v", err)
	}
	err = yaml.Unmarshal(yamlFile, &YamlConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to parse config file: %v", err)
	}
	if YamlConfig.Model.MaxTokens == 0 {
		YamlConfig.Model.MaxTokens = 25600
	}
	return &YamlConfig, nil
}
