package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadConfigMaxViewImages(t *testing.T) {
	cases := []struct {
		name string
		yaml string
		want int
	}{
		{"omitted uses default", "model:\n  model: test\n", DefaultMaxViewImages},
		{"explicit zero means unlimited", "model:\n  max_view_images: 0\n", 0},
		{"explicit value is kept", "model:\n  max_view_images: 42\n", 42},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "hyperbot.yaml")
			if err := os.WriteFile(path, []byte(tc.yaml), 0644); err != nil {
				t.Fatal(err)
			}
			cfg, err := LoadConfig(path)
			if err != nil {
				t.Fatalf("LoadConfig: %v", err)
			}
			if got := cfg.Model.MaxViewImagesLimit(); got != tc.want {
				t.Fatalf("MaxViewImagesLimit() = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestConfigNormalizeAndValidate(t *testing.T) {
	cfg := Config{
		Model: Model{
			Model:   "  deepseek-chat  ",
			APIType: "  OpenAI ",
		},
	}
	cfg.Normalize()
	if cfg.Model.Model != "deepseek-chat" || cfg.Model.APIType != APITypeOpenAI {
		t.Fatalf("Normalize did not clean fields: %+v", cfg.Model)
	}
	if cfg.Model.MaxTokens != DefaultMaxTokens {
		t.Fatalf("MaxTokens = %d, want %d", cfg.Model.MaxTokens, DefaultMaxTokens)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate valid config: %v", err)
	}

	bad := cfg
	bad.Model.APIType = "unknown"
	if err := bad.Validate(); err == nil {
		t.Fatal("Validate must reject unsupported apitype")
	}

	emptyModel := cfg
	emptyModel.Model.Model = "  "
	if err := emptyModel.Validate(); err == nil {
		t.Fatal("Validate must reject empty model name")
	}
}
