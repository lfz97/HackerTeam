package models

import (
	"fmt"
	"strings"

	"HackerTeam/service/engine/config"

	"trpc.group/trpc-go/trpc-agent-go/model"
	"trpc.group/trpc-go/trpc-agent-go/model/openai"
)

// Options 控制统一模型工厂的调用方扩展开关。
type Options struct {
	// AllowImageContent 为 true 时在 OpenAI 协议下关闭纯文本降级，透传图片消息。
	AllowImageContent bool
}

// New 根据配置中的 APIType 构造模型实例，未知协议返回错误而非静默 nil。
func New(cfg config.Model, opts ...Options) (model.Model, error) {
	var opt Options
	if len(opts) > 0 {
		opt = opts[0]
	}
	switch strings.ToLower(strings.TrimSpace(cfg.APIType)) {
	case config.APITypeOpenAI:
		var extra []openai.Option
		if opt.AllowImageContent {
			// DeepSeek 变体默认按纯文本发 user 消息会丢弃图片块，开启 Vision 时须显式覆盖为多模态
			extra = append(extra, openai.WithTextOnlyMessageContent(false))
		}
		return Openai(cfg, extra...), nil
	case config.APITypeAnthropic:
		return Anthropic(cfg), nil
	default:
		return nil, fmt.Errorf("unsupported API type %q, check model.apitype in config", cfg.APIType)
	}
}
