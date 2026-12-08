package localexec

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"trpc.group/trpc-go/trpc-agent-go/tool"
)

func inlineJSONSize(t *testing.T, res map[string]string) int {
	t.Helper()
	b, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	return len(b)
}

func TestDeliverEscapedOverflowSpills(t *testing.T) {
	// 0xB4 经 JSON 转义膨胀 6 倍：8KB(~48KB) 内联，11KB(>64KB) 落盘
	for _, tc := range []struct {
		kb    int
		spill bool
	}{
		{8, false},
		{11, true},
	} {
		data := make([]byte, tc.kb<<10)
		for i := range data {
			data[i] = 0xB4
		}
		res := map[string]string{}
		if err := deliver(res, data, "test-invalid"); err != nil {
			t.Fatalf("deliver: %v", err)
		}
		if got := res["outputFile"] != ""; got != tc.spill {
			t.Fatalf("%dKB invalid bytes: spilled = %v, want %v (inline json %d bytes)",
				tc.kb, got, tc.spill, inlineJSONSize(t, res))
		}
		if size := inlineJSONSize(t, res); size > inlineMaxBytes {
			t.Fatalf("%dKB invalid bytes: inline result is %d bytes (json), over the %d-byte limit",
				tc.kb, size, inlineMaxBytes)
		}
	}
}

func TestDeliverControlCharsSpill(t *testing.T) {
	data := make([]byte, 32<<10)
	res := map[string]string{}
	if err := deliver(res, data, "test-control"); err != nil {
		t.Fatalf("deliver: %v", err)
	}
	if res["outputFile"] == "" {
		t.Fatalf("expected spill, got inline result of %d bytes (json)", inlineJSONSize(t, res))
	}
	if res["totalBytes"] != strconv.Itoa(len(data)) {
		t.Fatalf("totalBytes = %q, want %d", res["totalBytes"], len(data))
	}
}

func TestDeliverValidUTF8Inlines(t *testing.T) {
	data := []byte(strings.Repeat("hello\n", 100))
	res := map[string]string{}
	if err := deliver(res, data, "test-inline"); err != nil {
		t.Fatalf("deliver: %v", err)
	}
	if res["outputFile"] != "" {
		t.Fatalf("unexpected spill: %s", res["outputFile"])
	}
	if res["output"] != string(data) {
		t.Fatal("output should be the original text")
	}
	// 少量非法字节未超预算时也原样保留
	bad := []byte("ok \xB4\xD6 tail")
	res2 := map[string]string{}
	if err := deliver(res2, bad, "test-bad"); err != nil {
		t.Fatalf("deliver: %v", err)
	}
	if res2["output"] != string(bad) {
		t.Fatalf("output = %q, want %q", res2["output"], string(bad))
	}
}

func TestDeliverOverRawLimitSpills(t *testing.T) {
	big := make([]byte, inlineMaxBytes+1)
	res := map[string]string{}
	if err := deliver(res, big, "test-big"); err != nil {
		t.Fatalf("deliver: %v", err)
	}
	if res["outputFile"] == "" {
		t.Fatal("expected spill for output over the raw byte limit")
	}
}

func TestCommandRunAndStatusRespectCtxCancel(t *testing.T) {
	helperArgs := []string{"-test.run=^TestLocalexecHelperProcess$", "--", "localexec-helper"}

	t.Run("command_run", func(t *testing.T) {
		m := &Manager{jobs: map[string]*Job{}}
		t.Cleanup(func() {
			m.mu.Lock()
			ids := make([]string, 0, len(m.jobs))
			for id := range m.jobs {
				ids = append(ids, id)
			}
			m.mu.Unlock()
			for _, id := range ids {
				_ = m.Kill(id)
			}
		})

		runTool := getTools(m)[0].(tool.CallableTool)
		args, err := json.Marshal(map[string]any{
			"process": os.Args[0],
			"args":    helperArgs,
		})
		if err != nil {
			t.Fatalf("marshal args: %v", err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		timer := time.AfterFunc(50*time.Millisecond, cancel)
		defer timer.Stop()
		defer cancel()

		start := time.Now()
		_, err = runTool.Call(ctx, args)
		elapsed := time.Since(start)

		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v (elapsed %v)", err, elapsed)
		}
		if elapsed >= time.Second {
			t.Fatalf("command_run did not abort promptly on cancel: %v", elapsed)
		}
	})

	t.Run("command_status", func(t *testing.T) {
		m := &Manager{jobs: map[string]*Job{}}
		id := m.Submit(SubmitOptions{
			Command: os.Args[0],
			Args:    helperArgs,
		})
		if err := m.Start(id); err != nil {
			t.Fatalf("start helper: %v", err)
		}
		t.Cleanup(func() { _ = m.Kill(id) })

		statusTool := getTools(m)[1].(tool.CallableTool)
		args, err := json.Marshal(map[string]any{
			"id":           id,
			"wait_seconds": 10,
		})
		if err != nil {
			t.Fatalf("marshal args: %v", err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		timer := time.AfterFunc(50*time.Millisecond, cancel)
		defer timer.Stop()
		defer cancel()

		start := time.Now()
		_, err = statusTool.Call(ctx, args)
		elapsed := time.Since(start)

		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v (elapsed %v)", err, elapsed)
		}
		if elapsed >= time.Second {
			t.Fatalf("command_status did not abort promptly on cancel: %v", elapsed)
		}
	})
}

func TestLocalExecToolNamesAndParamErrors(t *testing.T) {
	m := &Manager{jobs: map[string]*Job{}}
	tls := getTools(m)
	want := []string{
		"command_run",
		"command_status",
		"command_output",
		"command_intervene",
		"command_kill",
	}
	if len(tls) != len(want) {
		t.Fatalf("getTools count = %d, want %d", len(tls), len(want))
	}
	for i, w := range want {
		if got := tls[i].Declaration().Name; got != w {
			t.Fatalf("tool[%d].Name = %q, want %q", i, got, w)
		}
	}

	statusTool := tls[1].(tool.CallableTool)
	if _, err := statusTool.Call(context.Background(), []byte(`{"wait_seconds":-1}`)); err == nil || !strings.Contains(err.Error(), "`wait_seconds`") {
		t.Fatalf("expected `wait_seconds` error, got %v", err)
	}
	outputTool := tls[2].(tool.CallableTool)
	if _, err := outputTool.Call(context.Background(), []byte(`{"id":""}`)); err == nil || !strings.Contains(err.Error(), "`id`") {
		t.Fatalf("expected `id` error, got %v", err)
	}
}
