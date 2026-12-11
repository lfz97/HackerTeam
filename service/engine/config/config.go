package config

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v2"
)

// Model 描述模型连接与生成参数。
type Model struct {
	Model                       string `yaml:"model"`
	BaseURL                     string `yaml:"baseurl"`
	APIKey                      string `yaml:"apikey"`
	APIType                     string `yaml:"apitype"`
	AnthropicAuthHeaderTransfer bool   `yaml:"anthropicAuthHeaderTransfer"`
	Stream                      bool   `yaml:"stream"`
	ContextWindow               int    `yaml:"contextwindow"`
	MaxTokens                   int    `yaml:"maxtokens"` // 0 时默认 25600
	ShowReasoning               bool   `yaml:"show_reasoning"`
	ReasoningEffort             string `yaml:"reasoning_effort"` // 思考强度档位（low/medium/high/max），留空不下发
	Vision                      bool   `yaml:"vision"`           // 为 true 时注册 view_image 工具
	MaxViewImages               *int   `yaml:"max_view_images"`  // 请求视图图片上限与单轮投递上限，默认 100，0 表示不限制
	HttpTimeout                 int    `yaml:"httptimeout"`
}

// MaxViewImagesLimit 返回图片上限；未配置默认 100，0 表示不限制。
func (m *Model) MaxViewImagesLimit() int {
	if m.MaxViewImages == nil {
		return DefaultMaxViewImages
	}
	return *m.MaxViewImages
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
	HttpMcp       []HttpMCP     `yaml:"http_mcp"`
	StdinMcp      []StdinMCP    `yaml:"stdin_mcp"`
	Observability Observability `yaml:"observability"`
}

// LoadConfig 读取并解析 YAML 配置文件。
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
	YamlConfig.Normalize()
	return &YamlConfig, nil
}

// Normalize 规范化全局配置并填充默认值。
func (c *Config) Normalize() {
	c.Model.Normalize()
}

// Validate 校验全局配置在运行期的有效性。
func (c *Config) Validate() error {
	if c == nil {
		return fmt.Errorf("config is nil")
	}
	return c.Model.Validate()
}
