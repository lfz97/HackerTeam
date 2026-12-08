package models

import (
	"HackerTeam/service/engine/config"
	"strings"
	"time"

	openaiopt "github.com/openai/openai-go/option"
	"trpc.group/trpc-go/trpc-agent-go/model/openai"
)

// Openai 构造兼容 OpenAI 协议的模型实例，通过 extra 传入调用方专属选项。
func Openai(config config.Model, extra ...openai.Option) *openai.Model {
	opts := []openai.Option{
		openai.WithBaseURL(config.BaseURL),
		openai.WithAPIKey(config.APIKey),
		// 关闭 system 前置重排，避免动态状态栏被移入前缀而破坏前缀缓存
		openai.WithOptimizeForCache(false),
		openai.WithOpenAIOptions(openaiopt.WithRequestTimeout(time.Duration(config.HttpTimeout) * time.Second)),
		openai.WithContextWindow(config.ContextWindow),
	}

	if strings.Contains(config.Model, "deepseek") {
		opts = append(opts,
			openai.WithVariant(openai.VariantDeepSeek),
			// reasoning 为空时框架不拼接推理字段，会导致 API 报错
			openai.WithReasoningContentBackfill(true),
		)
	}

	opts = append(opts, extra...)
	modelInstance := openai.New(
		config.Model,
		opts...,
	)
	return modelInstance
}
