package engine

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
	taskTools := taskrun.NewTools(nil) // 仅验证装配，不执行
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

	for _, name := range []string{"todo_write", "start_task_run", "list_task_runs", "get_task_run", "wait_task_run", "cancel_task_run"} {
		if !opTools[name] {
			t.Errorf("operator missing %q", name)
		}
		if wkTools[name] {
			t.Errorf("worker must not have %q", name)
		}
	}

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

// TestViewToolIsCallableThroughFramework 验证 view_image 实现 CallableTool，防止包装层遗漏 Call 方法导致运行时被框架拒绝。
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
	if _, err := callable.Call(context.Background(), []byte(`{"path":""}`)); err == nil ||
		!strings.Contains(err.Error(), "`path` cannot be empty") {
		t.Fatalf("Call must reach ViewImage's own validation, got err=%v", err)
	}
}
