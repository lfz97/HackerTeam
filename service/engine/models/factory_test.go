package models

import (
	"testing"

	"HackerTeam/service/engine/config"
)

func TestNewModelFactory(t *testing.T) {
	mOpenAI, err := New(config.Model{APIType: "OpenAI", Model: "gpt-4o"})
	if err != nil || mOpenAI == nil {
		t.Fatalf("New openai failed: mdl=%v err=%v", mOpenAI, err)
	}
	if got := mOpenAI.Info().Name; got != "gpt-4o" {
		t.Fatalf("openai model name = %q, want gpt-4o", got)
	}

	mAnthropic, err := New(config.Model{APIType: "anthropic", Model: "claude-sonnet-4-5"})
	if err != nil || mAnthropic == nil {
		t.Fatalf("New anthropic failed: mdl=%v err=%v", mAnthropic, err)
	}
	if got := mAnthropic.Info().Name; got != "claude-sonnet-4-5" {
		t.Fatalf("anthropic model name = %q, want claude-sonnet-4-5", got)
	}

	if mdl, err := New(config.Model{APIType: "unknown", Model: "x"}); err == nil || mdl != nil {
		t.Fatalf("New unknown apitype must return error, got mdl=%v err=%v", mdl, err)
	}
}
