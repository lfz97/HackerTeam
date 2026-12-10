package engine

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"HackerTeam/service/engine/config"

	"trpc.group/trpc-go/trpc-agent-go/agent"
	"trpc.group/trpc-go/trpc-agent-go/agent/llmagent"
	"trpc.group/trpc-go/trpc-agent-go/model"
	"trpc.group/trpc-go/trpc-agent-go/model/tiktoken"
	"trpc.group/trpc-go/trpc-agent-go/runner"
	"trpc.group/trpc-go/trpc-agent-go/session"
	"trpc.group/trpc-go/trpc-agent-go/session/inmemory"
	"trpc.group/trpc-go/trpc-agent-go/tool"
	"trpc.group/trpc-go/trpc-agent-go/tool/function"
)

func TestCompactionTokenThresholds(t *testing.T) {
	tests := []struct {
		contextWindow int
		wantPass1     int
		wantPass2     int
	}{
		{contextWindow: 1000000, wantPass1: 32768, wantPass2: 24576},
		{contextWindow: 500000, wantPass1: 32768, wantPass2: 24576},
		{contextWindow: 499999, wantPass1: 24576, wantPass2: 16384},
		{contextWindow: 200000, wantPass1: 24576, wantPass2: 16384},
		{contextWindow: 128000, wantPass1: 24576, wantPass2: 16384},
		{contextWindow: 127999, wantPass1: 8192, wantPass2: 8192},
		{contextWindow: 64000, wantPass1: 8192, wantPass2: 8192},
		{contextWindow: 8192, wantPass1: 8192, wantPass2: 8192},
		{contextWindow: 0, wantPass1: 8192, wantPass2: 8192},
		{contextWindow: -1, wantPass1: 8192, wantPass2: 8192},
	}
	for _, tc := range tests {
		p1, p2 := compactionTokenThresholds(tc.contextWindow)
		if p1 != tc.wantPass1 || p2 != tc.wantPass2 {
			t.Errorf("compactionTokenThresholds(%d) = (%d, %d), want (%d, %d)",
				tc.contextWindow, p1, p2, tc.wantPass1, tc.wantPass2)
		}
	}
}

func TestBuildAgentDisablesOnDemandSessionTools(t *testing.T) {
	e := newAgentTopologyEngine()
	e.config.replace(&config.Config{Model: config.Model{
		APIType:       "openai",
		Model:         "deepseek-v4.1-flash",
		MaxTokens:     25600,
		ContextWindow: 1000000,
	}})

	operator, err := e.initOperator()
	if err != nil {
		t.Fatalf("initOperator: %v", err)
	}
	worker, err := e.initWorker()
	if err != nil {
		t.Fatalf("initWorker: %v", err)
	}

	inv := &agent.Invocation{
		Session: session.NewSession("HackerTeam", "u", "s"),
	}
	for label, ag := range map[string]*llmagent.LLMAgent{"operator": operator, "worker": worker} {
		staticSet := toolNameSet(ag.Tools())
		invSet := toolNameSet(ag.FilterTools(agent.NewInvocationContext(context.Background(), inv)))
		for _, forbidden := range []string{"session_load", "session_search"} {
			if staticSet[forbidden] {
				t.Errorf("%s static tools unexpectedly expose %q", label, forbidden)
			}
			if invSet[forbidden] {
				t.Errorf("%s invocation tools unexpectedly expose %q", label, forbidden)
			}
		}
	}
}

type scriptedModel struct {
	contextWindow int
	mu            sync.Mutex
	requests      []*model.Request
	step          int
}

func (m *scriptedModel) Info() model.Info {
	return model.Info{Name: "deepseek-v4.1-flash", ContextWindow: m.contextWindow}
}

func (m *scriptedModel) GenerateContent(_ context.Context, req *model.Request) (<-chan *model.Response, error) {
	m.mu.Lock()
	m.requests = append(m.requests, req)
	step := m.step
	m.step++
	m.mu.Unlock()

	ch := make(chan *model.Response, 1)
	var resp *model.Response
	switch step {
	case 0:
		resp = &model.Response{
			ID:   "resp-0",
			Done: true,
			Choices: []model.Choice{{
				Index: 0,
				Message: model.Message{
					Role: model.RoleAssistant,
					ToolCalls: []model.ToolCall{{
						Type: "function",
						ID:   "call-medium",
						Function: model.FunctionDefinitionParam{
							Name:      "dummy_fetch",
							Arguments: []byte(`{"key":"medium"}`),
						},
					}},
				},
			}},
		}
	case 3:
		resp = &model.Response{
			ID:   "resp-3",
			Done: true,
			Choices: []model.Choice{{
				Index: 0,
				Message: model.Message{
					Role: model.RoleAssistant,
					ToolCalls: []model.ToolCall{{
						Type: "function",
						ID:   "call-huge",
						Function: model.FunctionDefinitionParam{
							Name:      "dummy_fetch",
							Arguments: []byte(`{"key":"huge"}`),
						},
					}},
				},
			}},
		}
	default:
		resp = &model.Response{
			ID:   fmt.Sprintf("resp-%d", step),
			Done: true,
			Choices: []model.Choice{{
				Index:   0,
				Message: model.NewAssistantMessage(fmt.Sprintf("ack-%d", step)),
			}},
		}
	}
	ch <- resp
	close(ch)
	return ch, nil
}

func TestContextCompactionOptionsBehavioral1M(t *testing.T) {
	counter, err := tiktoken.New("deepseek-v4.1-flash")
	if err != nil {
		t.Fatalf("tiktoken: %v", err)
	}
	ctx := context.Background()

	mediumPayload := "MEDIUM_HEAD\n" + strings.Repeat("alpha beta gamma delta ", 3000) + "\nMEDIUM_TAIL"
	medToks, _ := counter.CountTokens(ctx, model.Message{Role: model.RoleTool, ToolName: "dummy_fetch", Content: mediumPayload})
	if medToks <= 8192 || medToks >= 24576 {
		t.Fatalf("expected medium payload between 8192 and 24576 tokens, got %d", medToks)
	}

	hugePayload := "HUGE_HEAD\n" + strings.Repeat("alpha beta gamma delta ", 7000) + "\nHUGE_TAIL"
	hugeToks, _ := counter.CountTokens(ctx, model.Message{Role: model.RoleTool, ToolName: "dummy_fetch", Content: hugePayload})
	if hugeToks <= 24576 {
		t.Fatalf("expected huge payload > 24576 tokens, got %d", hugeToks)
	}

	payloads := map[string]string{"medium": mediumPayload, "huge": hugePayload}
	fetchTool := function.NewFunctionTool(
		func(_ context.Context, in struct {
			Key string `json:"key"`
		}) (string, error) {
			return payloads[in.Key], nil
		},
		function.WithName("dummy_fetch"),
		function.WithDescription("Returns test fixture payload by key"),
	)

	sm := &scriptedModel{contextWindow: 1000000}
	opts := []llmagent.Option{
		llmagent.WithModel(sm),
		llmagent.WithTools([]tool.Tool{fetchTool}),
	}
	opts = append(opts, contextCompactionOptions(1000000, counter)...)

	ag := llmagent.New("compact-test", opts...)
	sessSvc := inmemory.NewSessionService()
	defer sessSvc.Close()
	r := runner.NewRunner("compact-app", ag, runner.WithSessionService(sessSvc))
	defer r.Close()

	runTurn := func(msg string) {
		t.Helper()
		runCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		ch, runErr := r.Run(runCtx, "u", "s-1m", model.NewUserMessage(msg), agent.WithRequestID("req-"+msg))
		if runErr != nil {
			t.Fatalf("r.Run(%q): %v", msg, runErr)
		}
		for ev := range ch {
			if ev != nil && ev.Error != nil {
				t.Fatalf("turn %q error: %v", msg, ev.Error)
			}
		}
	}

	runTurn("t1")
	// 推进一轮使 Turn 1 离开 KeepRecentRequests=1 保护区
	runTurn("t2")
	runTurn("t3")

	sm.mu.Lock()
	defer sm.mu.Unlock()
	if len(sm.requests) < 5 {
		t.Fatalf("expected >=5 model requests, got %d", len(sm.requests))
	}

	req4 := sm.requests[4]
	if _, hasLoad := req4.Tools["session_load"]; hasLoad {
		t.Fatal("req4 must not expose session_load tool")
	}
	if _, hasSearch := req4.Tools["session_search"]; hasSearch {
		t.Fatal("req4 must not expose session_search tool")
	}

	var sawMediumIntact, sawHugeTruncated bool
	for _, msg := range req4.Messages {
		if msg.Role != model.RoleTool {
			continue
		}
		if strings.Contains(msg.Content, "MEDIUM_HEAD") && strings.Contains(msg.Content, "MEDIUM_TAIL") {
			if strings.Contains(msg.Content, "[elided]") || strings.Contains(msg.Content, "characters truncated") {
				t.Fatalf("12K medium tool result in 1M window must stay uncompacted, got: %.120q", msg.Content)
			}
			sawMediumIntact = true
		}
		if strings.Contains(msg.Content, "HUGE_HEAD") {
			if !strings.Contains(msg.Content, "characters truncated") || !strings.Contains(msg.Content, "HUGE_TAIL") {
				t.Fatalf("28K huge tool result must be Pass-2 head+tail truncated, got len=%d", len(msg.Content))
			}
			if strings.Contains(msg.Content, "session_load") {
				t.Fatalf("Pass-2 truncation hint must not advertise disabled session_load, got: %.200q", msg.Content[len(msg.Content)-200:])
			}
			sawHugeTruncated = true
		}
	}
	if !sawMediumIntact {
		t.Fatal("expected Turn 1's 12K tool output to remain intact in Turn 3 request")
	}
	if !sawHugeTruncated {
		t.Fatal("expected Turn 3's 28K tool output to be head+tail truncated by Pass 2")
	}
}

func TestSessionSummaryInjectsIntoUserForBothAgents(t *testing.T) {
	e := newAgentTopologyEngine()
	e.config.replace(&config.Config{Model: config.Model{
		APIType:       "openai",
		Model:         "deepseek-v4.1-flash",
		MaxTokens:     4096,
		ContextWindow: 128000,
	}})

	operator, err := e.initOperator()
	if err != nil {
		t.Fatalf("initOperator: %v", err)
	}
	worker, err := e.initWorker()
	if err != nil {
		t.Fatalf("initWorker: %v", err)
	}

	const summaryMarker = "PRIOR_ENGAGEMENT_SUMMARY_TOKEN"
	for name, ag := range map[string]*llmagent.LLMAgent{
		"operator": operator,
		"worker":   worker,
	} {
		t.Run(name, func(t *testing.T) {
			sm := &scriptedModel{contextWindow: 128000, step: 1}
			ag.SetModel(sm)

			sess := session.NewSession("HackerTeam", "u", "s-"+name)
			sess.Summaries = map[string]*session.Summary{
				session.SummaryFilterKeyAllContents: {
					Summary:   summaryMarker,
					UpdatedAt: time.Now().UTC(),
				},
			}
			inv := agent.NewInvocation(
				agent.WithInvocationSession(sess),
				agent.WithInvocationMessage(model.NewUserMessage("continue assessment")),
			)

			ch, runErr := ag.Run(context.Background(), inv)
			if runErr != nil {
				t.Fatalf("ag.Run: %v", runErr)
			}
			for ev := range ch {
				if ev != nil && ev.Error != nil {
					t.Fatalf("event error: %v", ev.Error)
				}
				if ev != nil && ev.RequiresCompletion {
					key := agent.GetAppendEventNoticeKey(ev.ID)
					_ = inv.AddNoticeChannel(context.Background(), key)
					_ = inv.NotifyCompletion(context.Background(), key)
				}
			}

			sm.mu.Lock()
			defer sm.mu.Unlock()
			if len(sm.requests) != 1 {
				t.Fatalf("requests=%d, want 1", len(sm.requests))
			}

			var sawInUser, sawInSystem bool
			for _, msg := range sm.requests[0].Messages {
				if !strings.Contains(msg.Content, summaryMarker) {
					continue
				}
				switch msg.Role {
				case model.RoleUser:
					sawInUser = true
				case model.RoleSystem:
					sawInSystem = true
				}
			}
			if !sawInUser || sawInSystem {
				t.Fatalf("summary injection mismatch: sawInUser=%v sawInSystem=%v", sawInUser, sawInSystem)
			}
		})
	}
}
