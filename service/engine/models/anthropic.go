package models

import (
	"HackerTeam/service/engine/config"
	"fmt"
	"time"

	"github.com/anthropics/anthropic-sdk-go/option"
	"trpc.group/trpc-go/trpc-agent-go/model/anthropic"
)

// Anthropic 构造兼容 Anthropic 协议的模型实例。
func Anthropic(config config.Model) *anthropic.Model {
	var modelInstance *anthropic.Model
	opts := []anthropic.Option{
		anthropic.WithBaseURL(config.BaseURL),
		anthropic.WithAnthropicClientOptions(option.WithRequestTimeout(time.Duration(config.HttpTimeout) * time.Second)),
		anthropic.WithContextWindow(config.ContextWindow),
	}
	if config.AnthropicAuthHeaderTransfer {
		opts = append(opts, anthropic.WithAnthropicClientOptions(option.WithHeader("Authorization", fmt.Sprintf("Bearer %s", config.APIKey))))
		modelInstance = anthropic.New(
			config.Model,
			opts...,
		)

	} else {
		opts = append(opts, anthropic.WithAPIKey(config.APIKey))
		modelInstance = anthropic.New(
			config.Model,
			opts...,
		)

	}
	return modelInstance
}
