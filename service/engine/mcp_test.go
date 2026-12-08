package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"HackerTeam/service/engine/config"

	"trpc.group/trpc-go/trpc-agent-go/tool"
)

type fakeToolset struct {
	name   string
	closed bool
}

func (f *fakeToolset) Tools(context.Context) []tool.Tool { return nil }
func (f *fakeToolset) Close() error                      { f.closed = true; return nil }
func (f *fakeToolset) Name() string                      { return f.name }

func fakes(names ...string) []tool.ToolSet {
	out := []tool.ToolSet{}
	for _, n := range names {
		out = append(out, &fakeToolset{name: n})
	}
	return out
}

func namesOf(ts []tool.ToolSet) []string {
	got := []string{}
	for _, t := range ts {
		got = append(got, t.Name())
	}
	return got
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func engineWith(running []tool.ToolSet) *Engine {
	return &Engine{mcpToolsets: running}
}

func TestDiffInitialLoad(t *testing.T) {
	e := engineWith(nil)
	latest := fakes("a", "b")
	e.diffMCPtoolsets(latest)

	if got := namesOf(e.mcpToolsets); !equalStrings(got, []string{"a", "b"}) {
		t.Fatalf("空状态应原样启用清单，得到 %v", got)
	}
	if e.mcpToolsets[0] != latest[0] || e.mcpToolsets[1] != latest[1] {
		t.Fatal("新增条目应启用新造的实例")
	}
}

func TestDiffSameNameReusesRunningInstances(t *testing.T) {
	running := fakes("a", "b")
	e := engineWith(running)
	fa := running[0].(*fakeToolset)
	fb := running[1].(*fakeToolset)

	e.diffMCPtoolsets(fakes("a", "b"))

	if fa.closed || fb.closed {
		t.Fatalf("同名实例不应被 Close: a.closed=%v b.closed=%v", fa.closed, fb.closed)
	}
	if e.mcpToolsets[0] != tool.ToolSet(fa) || e.mcpToolsets[1] != tool.ToolSet(fb) {
		t.Fatal("同名实例应指针原样复用（运行中的实例），而不是换成新造的")
	}
}

func TestDiffRename(t *testing.T) {
	running := fakes("a", "b")
	e := engineWith(running)
	fa := running[0].(*fakeToolset)
	fb := running[1].(*fakeToolset)

	latest := fakes("b", "c")
	e.diffMCPtoolsets(latest)

	if !fa.closed {
		t.Fatal("改名的旧实例（a）应被 Close（stdio 杀子进程）")
	}
	if fb.closed {
		t.Fatal("未受影响的实例（b）不应被 Close")
	}
	if len(e.mcpToolsets) != 2 {
		t.Fatalf("应为 2 个实例，得到 %v", namesOf(e.mcpToolsets))
	}
	byName := map[string]tool.ToolSet{}
	for _, ts := range e.mcpToolsets {
		byName[ts.Name()] = ts
	}
	if byName["b"] != tool.ToolSet(fb) {
		t.Fatal("b 应指针复用（运行中的实例）")
	}
	if byName["c"] != latest[1] {
		t.Fatal("新名字 c 应启用新造的实例")
	}
}

func TestDiffRemovalAndDisable(t *testing.T) {
	running := fakes("a", "b")
	e := engineWith(running)
	fa := running[0].(*fakeToolset)
	fb := running[1].(*fakeToolset)

	e.diffMCPtoolsets(nil)

	if !fa.closed || !fb.closed {
		t.Fatalf("消失的实例都应被关闭: a.closed=%v b.closed=%v", fa.closed, fb.closed)
	}
	if len(e.mcpToolsets) != 0 {
		t.Fatal("清单空了应清空 toolsets")
	}
}

// TestDiffSameNameMeansReuseOnly 记录行为边界：按名称匹配复用，修改同 name 配置需改名或禁用重开。
func TestDiffSameNameMeansReuseOnly(t *testing.T) {
	running := fakes("a")
	e := engineWith(running)
	fa := running[0].(*fakeToolset)

	e.diffMCPtoolsets(fakes("a"))

	if fa.closed || e.mcpToolsets[0] != tool.ToolSet(fa) {
		t.Fatal("精简版按名字匹配：同名一律复用旧实例（这是语义记录，不是缺陷）")
	}
}

func TestLoadMCPFromConfig(t *testing.T) {
	e := &Engine{}
	e.config.replace(&config.Config{
		HttpMcp: []config.HttpMCP{
			{Name: "http1", Enabled: true, Type: config.Streamable_HTTP, Endpoint: "http://x"},
			{Name: "off", Enabled: false, Type: config.Streamable_HTTP, Endpoint: "http://z"},
			{Enabled: true, Type: config.Streamable_HTTP, Endpoint: "http://y"},
		},
		StdinMcp: []config.StdinMCP{
			{Name: "stdio1", Enabled: true, Command: "npx", Args: []string{"-y", "mcp"}},
		},
	})

	latest := e.loadMCPFromConfig()

	if got := namesOf(latest); !equalStrings(got, []string{"http1", "mcp_1", "stdio1"}) {
		t.Fatalf("应构建 http1/mcp_1/stdio1（禁用跳过、未命名给默认名），得到 %v", got)
	}
}

func TestFlushPopulatesMCPCountForStartupBanner(t *testing.T) {
	root := t.TempDir()
	cfgDir := filepath.Join(root, ".HackerTeam")
	skillsDir := filepath.Join(cfgDir, "Skills")
	cwd := filepath.Join(root, "cwd")
	for _, d := range []string{cfgDir, skillsDir, cwd} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfgPath := filepath.Join(cfgDir, "HackerTeam.yaml")
	yamlBody := `user:
  userid: "uid-test"
model:
  model: "deepseek-chat"
  baseurl: "https://api.deepseek.com"
  apikey: "sk-test"
  apitype: "openai"
  contextwindow: 64000
http_mcp:
  - name: "http1"
    enabled: true
    type: "streamable_http"
    endpoint: "http://127.0.0.1:19999/mcp"
  - name: "http_off"
    enabled: false
    type: "streamable_http"
    endpoint: "http://127.0.0.1:19998/mcp"
stdin_mcp:
  - name: "stdio1"
    enabled: true
    command: "definitely-not-invoked-at-flush"
    args: ["--flag"]
`
	if err := os.WriteFile(cfgPath, []byte(yamlBody), 0o600); err != nil {
		t.Fatal(err)
	}

	e := &Engine{
		Agentname:            "HackerTeam",
		CWD:                  cwd,
		ExeDir:               root,
		ConfigFolderPath:     cfgDir,
		HackerTeamConfigPath: cfgPath,
		SkillsFolderPath:     skillsDir,
	}
	if err := e.flush(); err != nil {
		t.Fatalf("flush failed: %v", err)
	}
	t.Cleanup(func() { e.Shutdown() })
	e.randomStartID()

	if len(e.mcpToolsets) != 2 {
		t.Fatalf("flush 应装载 2 个启用的 MCP（惰性未连接），实际 %d (%v)", len(e.mcpToolsets), namesOf(e.mcpToolsets))
	}
	lines := strings.Join(e.startupInfoLines(), "\n")
	if !strings.Contains(lines, "mcp 2") {
		t.Fatalf("startupInfoLines 应包含正确的 mcp 计数 'mcp 2'，实际:\n%s", lines)
	}

	if err := e.flush(); err != nil {
		t.Fatalf("second flush failed: %v", err)
	}
	if len(e.mcpToolsets) != 2 {
		t.Fatalf("second flush 应保留 2 个启用的 MCP，实际 %d", len(e.mcpToolsets))
	}
}
