package config

import (
	"os"
	"path/filepath"
	"testing"
)

const sampleYAML = `#用户配置
user:
  userid: "uid-1"

# 模型配置
model:
  model: "deepseek-reasoner"
  baseurl: "https://api.deepseek.com"
  apikey: "your-api-key" # 填你的 key
  apitype: "openai" # openai 或者 anthropic
  contextwindow: 128000 # 注释要原样保留

# MCP 服务配置
http_mcp:
  - name: "mcpexec"
    enabled: true
`

func TestUpdateModelFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "HackerTeam.yaml")
	if err := os.WriteFile(path, []byte(sampleYAML), 0644); err != nil {
		t.Fatal(err)
	}

	vals := map[string]string{
		"model":   "glm-5.3",
		"baseurl": "https://open.bigmodel.cn/api/paas/v4",
		"apikey":  "sk-test \"quoted\"",
		"apitype": "anthropic",
	}
	if err := UpdateModelFields(path, vals); err != nil {
		t.Fatalf("UpdateModelFields: %v", err)
	}

	// yaml.Marshal 重建文件不保留注释，此处仅验证字段与结构
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("updated yaml unparseable: %v", err)
	}
	if cfg.Model.Model != "glm-5.3" || cfg.Model.BaseURL != vals["baseurl"] ||
		cfg.Model.APIKey != vals["apikey"] || cfg.Model.APIType != "anthropic" {
		t.Fatalf("values not applied: %+v", cfg.Model)
	}

	if cfg.Model.ContextWindow != 128000 {
		t.Errorf("untouched field changed: contextwindow=%d", cfg.Model.ContextWindow)
	}
	if cfg.User.UserID != "uid-1" {
		t.Errorf("user block lost: %+v", cfg.User)
	}
	if len(cfg.HttpMcp) != 1 || cfg.HttpMcp[0].Name != "mcpexec" || !cfg.HttpMcp[0].Enabled {
		t.Errorf("http_mcp block lost: %+v", cfg.HttpMcp)
	}
}

func TestUpdateModelFieldsMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "HackerTeam.yaml")
	if err := UpdateModelFields(path, map[string]string{"apikey": "k"}); err == nil {
		t.Fatal("expected error for missing file, got nil")
	}
}

func TestUpdateModelFieldsTemplate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "HackerTeam.yaml")
	if err := os.WriteFile(path, []byte(Template), 0644); err != nil {
		t.Fatal(err)
	}

	vals := map[string]string{
		"model":   "glm-5.3",
		"baseurl": "https://open.bigmodel.cn/api/paas/v4",
		"apikey":  "sk-test \"quoted\" # not comment",
		"apitype": "anthropic",
	}
	if err := UpdateModelFields(path, vals); err != nil {
		t.Fatalf("UpdateModelFields: %v", err)
	}

	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("updated yaml unparseable: %v", err)
	}
	if cfg.Model.Model != "glm-5.3" || cfg.Model.BaseURL != vals["baseurl"] ||
		cfg.Model.APIKey != vals["apikey"] || cfg.Model.APIType != "anthropic" {
		t.Fatalf("values not applied: %+v", cfg.Model)
	}

	// 模板中的 {USERID} 占位符由 bootstrap 替换，此处按原值保留；默认注释的 mcp 段应为空
	if cfg.User.UserID != "{USERID}" {
		t.Errorf("user block lost: %+v", cfg.User)
	}
	if cfg.Model.ContextWindow != 1000000 || !cfg.Model.Stream || cfg.Model.MaxTokens != 25600 {
		t.Fatalf("untouched model fields changed: %+v", cfg.Model)
	}
	if cfg.Observability.Service != "langfuse" {
		t.Errorf("observability block lost: %+v", cfg.Observability)
	}
	if len(cfg.HttpMcp) != 0 || len(cfg.StdinMcp) != 0 {
		t.Errorf("mcp blocks should be empty by default: %+v %+v", cfg.HttpMcp, cfg.StdinMcp)
	}
}
