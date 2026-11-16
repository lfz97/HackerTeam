package engine

import (
	"context"
	"testing"

	"HackerTeam/service/engine/config"
)

func TestSummarizerResolverUsesLatestModelConfig(t *testing.T) {
	e := &Engine{}
	e.config.replace(&config.Config{Model: config.Model{APIType: "openai", Model: "first"}})
	resolve := e.summarizerResolver()

	first, err := resolve(context.Background(), nil)
	if err != nil {
		t.Fatalf("resolve() error = %v", err)
	}
	if got := first.Metadata()["model_name"]; got != "first" {
		t.Fatalf("model_name = %v, want %q", got, "first")
	}

	e.config.replace(&config.Config{Model: config.Model{APIType: "openai", Model: "second"}})
	second, err := resolve(context.Background(), nil)
	if err != nil {
		t.Fatalf("resolve() after config change error = %v", err)
	}
	if got := second.Metadata()["model_name"]; got != "second" {
		t.Fatalf("model_name after config change = %v, want %q", got, "second")
	}
}
