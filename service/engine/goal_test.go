package engine

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"HackerTeam/service/engine/config"

	"trpc.group/trpc-go/trpc-agent-go/agent"
	goalext "trpc.group/trpc-go/trpc-agent-go/agent/extension/goal"
	"trpc.group/trpc-go/trpc-agent-go/session"
	"trpc.group/trpc-go/trpc-agent-go/session/inmemory"
)

func newGoalTestEngine(t *testing.T) *Engine {
	t.Helper()
	e := GetEngineService("HackerTeam")
	e.config.replace(&config.Config{User: config.User{UserID: "user"}})
	e.SessionId = "session"
	e.SessionService_p = inmemory.NewSessionService()
	t.Cleanup(func() {
		if e.SessionService_p != nil {
			_ = e.SessionService_p.Close()
		}
	})
	return e
}

func readGoal(t *testing.T, e *Engine) (*goalext.Goal, bool) {
	t.Helper()
	sess, err := e.SessionService_p.GetSession(context.Background(), session.Key{
		AppName:   e.Agentname,
		UserID:    e.config.snapshot().User.UserID,
		SessionID: e.SessionId,
	})
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	if sess == nil {
		return nil, false
	}
	g, ok, err := goalext.GetGoal(sess)
	if err != nil {
		t.Fatalf("GetGoal: %v", err)
	}
	return g, ok
}

func TestStartGoalWritesActiveGoal(t *testing.T) {
	e := newGoalTestEngine(t)

	if err := e.StartGoal("  investigate 10.0.0.1  "); err != nil {
		t.Fatalf("StartGoal: %v", err)
	}

	g, ok := readGoal(t, e)
	if !ok {
		t.Fatal("goal state was not persisted")
	}
	if g.Objective != "investigate 10.0.0.1" {
		t.Errorf("objective=%q, want %q", g.Objective, "investigate 10.0.0.1")
	}
	if g.Status != goalext.GoalStatusActive {
		t.Errorf("status=%q, want active", g.Status)
	}
}

func TestStartGoalReplacesExistingGoal(t *testing.T) {
	e := newGoalTestEngine(t)

	if err := e.StartGoal("first"); err != nil {
		t.Fatalf("first StartGoal: %v", err)
	}
	if err := e.StartGoal("second"); err != nil {
		t.Fatalf("second StartGoal: %v", err)
	}

	g, ok := readGoal(t, e)
	if !ok {
		t.Fatal("goal state missing after replace")
	}
	if g.Objective != "second" {
		t.Errorf("objective=%q, want second", g.Objective)
	}
}

func TestStartGoalRejectsEmptyObjectiveAndRunningTurn(t *testing.T) {
	e := newGoalTestEngine(t)

	if err := e.StartGoal("   "); err == nil {
		t.Fatal("empty objective must be rejected")
	}
	if _, ok := readGoal(t, e); ok {
		t.Fatal("empty objective must not create a goal")
	}

	e.setRunning(true)
	if err := e.StartGoal("investigate"); err == nil {
		t.Fatal("running turn must reject StartGoal")
	}
	e.setRunning(false)
	if _, ok := readGoal(t, e); ok {
		t.Fatal("rejected StartGoal must not create a goal")
	}
}

func TestStartGoalRequiresSessionService(t *testing.T) {
	e := GetEngineService("HackerTeam")
	e.config.replace(&config.Config{User: config.User{UserID: "user"}})
	e.SessionId = "session"

	if err := e.StartGoal("investigate"); err == nil {
		t.Fatal("nil session service must be rejected")
	}
}

func TestInjectGoalStatusOnlyForActiveGoal(t *testing.T) {
	g, err := goalext.NewActiveGoal("investigate 10.0.0.1")
	if err != nil {
		t.Fatalf("NewActiveGoal: %v", err)
	}
	raw, err := json.Marshal(g)
	if err != nil {
		t.Fatalf("marshal goal: %v", err)
	}
	sess := &session.Session{}
	sess.SetState(goalext.DefaultStateKey, raw)
	inv := agent.NewInvocation(agent.WithInvocationSession(sess))
	ctx := agent.NewInvocationContext(context.Background(), inv)

	var status string
	injectGoalStatus(ctx, &status)
	if !strings.Contains(status, "[GOAL]") || !strings.Contains(status, "investigate 10.0.0.1") {
		t.Fatalf("active goal missing from status: %q", status)
	}

	g.Status = goalext.GoalStatusComplete
	raw, err = json.Marshal(g)
	if err != nil {
		t.Fatalf("marshal terminal goal: %v", err)
	}
	sess.SetState(goalext.DefaultStateKey, raw)
	status = ""
	injectGoalStatus(ctx, &status)
	if status != "" {
		t.Fatalf("terminal goal must not be injected: %q", status)
	}
}
