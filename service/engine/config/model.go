package config

import (
	"fmt"
	"strings"
)

const (
	// DefaultMaxViewImages 单轮最多投递的图片消息数默认值，同时也是请求视图图片保留上限。
	DefaultMaxViewImages = 100
	// DefaultMaxTokens 模型单次生成最大 token 默认值。
	DefaultMaxTokens = 25600

	APITypeOpenAI    = "openai"
	APITypeAnthropic = "anthropic"
)

// ValidateAPIType 校验 APIType 是否为受支持的协议类型。
func ValidateAPIType(apiType string) error {
	switch strings.ToLower(strings.TrimSpace(apiType)) {
	case APITypeOpenAI, APITypeAnthropic:
		return nil
	default:
		return fmt.Errorf("apitype must be %s or %s, got %q", APITypeOpenAI, APITypeAnthropic, apiType)
	}
}

// Normalize 规范化模型配置空白与大小写并填充默认值。
func (m *Model) Normalize() {
	m.Model = strings.TrimSpace(m.Model)
	m.BaseURL = strings.TrimSpace(m.BaseURL)
	m.APIKey = strings.TrimSpace(m.APIKey)
	if m.APIType != "" {
		m.APIType = strings.ToLower(strings.TrimSpace(m.APIType))
	}
	if m.MaxTokens == 0 {
		m.MaxTokens = DefaultMaxTokens
	}
	if m.MaxViewImages == nil {
		limit := DefaultMaxViewImages
		m.MaxViewImages = &limit
	}
}

// Validate 校验运行期必需的模型配置字段。
func (m Model) Validate() error {
	if strings.TrimSpace(m.Model) == "" {
		return fmt.Errorf("model.model is required")
	}
	if err := ValidateAPIType(m.APIType); err != nil {
		return err
	}
	if m.MaxTokens < 0 {
		return fmt.Errorf("model.maxtokens must be >= 0, got %d", m.MaxTokens)
	}
	if m.ContextWindow < 0 {
		return fmt.Errorf("model.contextwindow must be >= 0, got %d", m.ContextWindow)
	}
	if m.MaxViewImages != nil && *m.MaxViewImages < 0 {
		return fmt.Errorf("model.max_view_images must be >= 0, got %d", *m.MaxViewImages)
	}
	return nil
}
