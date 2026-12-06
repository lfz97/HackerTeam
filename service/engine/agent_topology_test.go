package engine

// Operator 与 Worker 的同源关系：两者必须挂同一套执行工具，Worker 只少掉
// 记忆 / todo / 调度这类"状态与权限"，不能少掉干活的能力。

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"HackerTeam/service/engine/config"
	functionTools "HackerTeam/service/engine/tools/functions"
	"HackerTeam/service/engine/tools/toolsets/localexec"
	"trpc.group/trpc-go/trpc-agent-go/tool"
	"trpc.group/trpc-go/trpc-agent-go/tool/taskrun"
)

func newAgentTopologyEngine() *Engine {
	m := config.Model{
		APIType:       "openai",
		Model:         "test-model",
		MaxTokens:     1024,
		ContextWindow: 8192,
	}
	e := &Engine{
		Agentname:   "HackerTeam",
		execToolSet: localexec.LocalExec(),
	}
	e.config.replace(&config.Config{Model: m})
	taskTools := taskrun.NewTools(nil) // 只验装配，不执行
	e.taskTools = &taskTools
	return e
}

func toolNameSet(tools []tool.Tool) map[string]bool {
	names := make(map[string]bool, len(tools))
	for _, t := range tools {
		if decl := t.Declaration(); decl != nil {
			names[decl.Name] = true
		}
	}
	return names
}

func TestOperatorAndWorkerShareExecutionTools(t *testing.T) {
	e := newAgentTopologyEngine()

	operator, err := e.initOperator()
	if err != nil {
		t.Fatalf("initOperator: %v", err)
	}
	worker, err := e.initWorker()
	if err != nil {
		t.Fatalf("initWorker: %v", err)
	}

	if got := operator.Info().Name; got != string(operatorName) {
		t.Fatalf("operator name=%q, want %q", got, operatorName)
	}
	if got := worker.Info().Name; got != string(workerName) {
		t.Fatalf("worker name=%q, want %q", got, workerName)
	}

	opTools := toolNameSet(operator.Tools())
	wkTools := toolNameSet(worker.Tools())

	// 干活的能力：两者都有
	for _, name := range []string{
		"command_run", "command_status", "command_output", "command_intervene", "command_kill",
	} {
		if !opTools[name] {
			t.Errorf("operator missing execution tool %q", name)
		}
		if !wkTools[name] {
			t.Errorf("worker missing execution tool %q", name)
		}
	}

	// 状态与权限：只有 Operator 有
	for _, name := range []string{"todo_write", "start_task_run", "list_task_runs", "get_task_run", "wait_task_run", "cancel_task_run"} {
		if !opTools[name] {
			t.Errorf("operator missing %q", name)
		}
		if wkTools[name] {
			t.Errorf("worker must not have %q", name)
		}
	}

	// Worker 多出来的工具 = 0：它是 Operator 去掉状态与调度后的同一份能力
	for name := range wkTools {
		if !opTools[name] {
			t.Errorf("worker has tool %q that operator does not", name)
		}
	}
}

func TestAgentPromptsResolveAllPlaceholders(t *testing.T) {
	e := newAgentTopologyEngine()
	e.EnvPrompt = "ENV"
	e.CommandExecutionPrompt = "CMD"
	e.VulnConsensusPrompt = "VULN"
	e.OutputConsensusPrompt = "OUTPUT"
	e.OutputDir = "/tmp/hackerteam-output"

	for _, path := range []string{"prompts/agents/operator.md", "prompts/agents/worker.md"} {
		got := e.assemblePrompt(path)
		if strings.Contains(got, "{{") {
			t.Errorf("%s still contains an unresolved placeholder", path)
		}
		if !strings.Contains(got, "/tmp/hackerteam-output") {
			t.Errorf("%s: {{OUTPUTDIR}} was not substituted", path)
		}
	}
}

func TestViewToolOnlyForOperatorWhenVisionEnabled(t *testing.T) {
	e := newAgentTopologyEngine()

	// 默认关闭：Operator 与 Worker 都看不到 view_image 工具。
	operator, err := e.initOperator()
	if err != nil {
		t.Fatalf("initOperator: %v", err)
	}
	worker, err := e.initWorker()
	if err != nil {
		t.Fatalf("initWorker: %v", err)
	}
	if toolNameSet(operator.Tools())["view_image"] {
		t.Fatal("view_image must stay hidden while model.vision is off")
	}
	if toolNameSet(worker.Tools())["view_image"] {
		t.Fatal("worker must never see the view_image tool")
	}

	// 打开 vision：只有 Operator 注册 view_image，Worker 仍然没有——它没有可延续的
	// 用户对话，图片消息对它没有归宿。
	e.config.replace(&config.Config{Model: config.Model{
		APIType:       "openai",
		Model:         "test-model",
		MaxTokens:     1024,
		ContextWindow: 8192,
		Vision:        true,
	}})
	operator, err = e.initOperator()
	if err != nil {
		t.Fatalf("initOperator (vision): %v", err)
	}
	worker, err = e.initWorker()
	if err != nil {
		t.Fatalf("initWorker (vision): %v", err)
	}
	if !toolNameSet(operator.Tools())["view_image"] {
		t.Fatal("operator must expose view_image when model.vision is on")
	}
	if toolNameSet(worker.Tools())["view_image"] {
		t.Fatal("worker must not expose view_image even with model.vision on")
	}
}

func TestAllBuiltinToolsFollowSnakeCase(t *testing.T) {
	e := newAgentTopologyEngine()
	e.config.replace(&config.Config{Model: config.Model{
		APIType:       "openai",
		Model:         "test-model",
		MaxTokens:     1024,
		ContextWindow: 8192,
		Vision:        true,
	}})
	operator, err := e.initOperator()
	if err != nil {
		t.Fatalf("initOperator: %v", err)
	}
	snakeRe := regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	for name := range toolNameSet(operator.Tools()) {
		if !snakeRe.MatchString(name) {
			t.Errorf("tool %q does not follow lowercase snake_case convention", name)
		}
	}
}

// view_image 必须是框架可执行的 CallableTool。HyperBot 曾用嵌入 tool.Tool 接口的包装层
// 挂 ResultFormatter：接口嵌入不提升 Call 方法，工具在运行时被框架拒绝
// （unsupported tool type），而声明与拓扑断言全部正常——只有真正经框架接口调一次
// 才暴露。移植时保留此回归。
func TestViewToolIsCallableThroughFramework(t *testing.T) {
	e := newAgentTopologyEngine()
	e.config.replace(&config.Config{Model: config.Model{
		APIType:       "openai",
		Model:         "test-model",
		MaxTokens:     1024,
		ContextWindow: 8192,
		Vision:        true,
	}})
	operator, err := e.initOperator()
	if err != nil {
		t.Fatalf("initOperator: %v", err)
	}

	var view tool.Tool
	for _, tl := range operator.Tools() {
		if d := tl.Declaration(); d != nil && d.Name == functionTools.ViewImageToolName {
			view = tl
		}
	}
	if view == nil {
		t.Fatal("operator must expose view_image when model.vision is on")
	}
	callable, ok := view.(tool.CallableTool)
	if !ok {
		t.Fatalf("view_image is %T, which is not tool.CallableTool", view)
	}
	// 错误必须来自工具自己的参数校验，而不是框架的类型拒绝。
	if _, err := callable.Call(context.Background(), []byte(`{"Path":""}`)); err == nil ||
		!strings.Contains(err.Error(), "`Path` cannot be empty") {
		t.Fatalf("Call must reach ViewImage's own validation, got err=%v", err)
	}
}
