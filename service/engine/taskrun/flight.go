package taskrun

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"trpc.group/trpc-go/trpc-agent-go/agent"
	"trpc.group/trpc-go/trpc-agent-go/agent/taskrun"
)

const (
	flightMaxRunning  = 3
	flightMaxFinished = 2
)

// AppendFlightStatus 将当前会话在途及最近结束的 task run 摘要追加到状态栏。
func (m *Manager) AppendFlightStatus(ctx context.Context, status *string) {
	if m == nil || m.controller == nil || status == nil {
		return
	}
	runs, err := m.listSessionRuns(ctx)
	if err != nil || len(runs) == 0 {
		return
	}

	// List 来自 map 遍历，按创建时间排序保证状态栏渲染稳定
	sort.Slice(runs, func(i, j int) bool { return runs[i].CreatedAt.Before(runs[j].CreatedAt) })

	now := time.Now()
	running := make([]string, 0, len(runs))
	finished := make([]string, 0, len(runs))
	for _, run := range runs {
		agentLabel := strings.TrimSpace(run.AgentName)
		if agentLabel == "" {
			agentLabel = "worker"
		}
		if run.Status.IsTerminal() {
			finished = append(finished, fmt.Sprintf("%s %s %s", agentLabel, run.Status, flightAgo(run.FinishedAt, now)))
			continue
		}
		running = append(running, fmt.Sprintf("%s %s", agentLabel, flightElapsed(now, run.StartedAt, run.CreatedAt)))
	}

	parts := make([]string, 0, 2)
	if len(running) > 0 {
		parts = append(parts, fmt.Sprintf("running=%d (%s)", len(running), strings.Join(flightHead(running, flightMaxRunning), " | ")))
	}
	if len(finished) > 0 {
		// finished 为正序切片，倒序截取最近结束的任务
		recent := make([]string, 0, flightMaxFinished)
		for i := len(finished) - 1; i >= 0 && len(recent) < flightMaxFinished; i-- {
			recent = append(recent, finished[i])
		}
		parts = append(parts, fmt.Sprintf("finished=%d (%s)", len(finished), strings.Join(recent, " | ")))
	}
	if len(parts) == 0 {
		return
	}

	if *status != "" {
		*status += "\n"
	}
	*status += "[IN-FLIGHT] task-runs: " + strings.Join(parts, " ")
}

func (m *Manager) listSessionRuns(ctx context.Context) ([]taskrun.Run, error) {
	if m == nil || m.controller == nil {
		return nil, nil
	}
	// 仅统计当前会话所属的 task run，避免 /new 后残留旧任务
	filter := taskrun.ListFilter{}
	if inv, ok := agent.InvocationFromContext(ctx); ok && inv != nil && inv.Session != nil {
		filter.OwnerUserID = inv.Session.UserID
		filter.ParentSessionID = inv.Session.ID
	}
	return m.controller.List(ctx, filter)
}

func flightHead(items []string, max int) []string {
	if len(items) <= max {
		return items
	}
	return items[:max]
}

// flightElapsed 优先用 StartedAt，排队阶段回落到 CreatedAt。
func flightElapsed(now time.Time, startedAt *time.Time, createdAt time.Time) string {
	t := createdAt
	if startedAt != nil && !startedAt.IsZero() {
		t = *startedAt
	}
	if t.IsZero() {
		return "?"
	}
	d := now.Sub(t)
	if d < 0 {
		d = 0
	}
	return shortDuration(d)
}

func flightAgo(t *time.Time, now time.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}
	d := now.Sub(*t)
	if d < 0 {
		d = 0
	}
	return shortDuration(d) + " ago"
}

func shortDuration(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	default:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	}
}
