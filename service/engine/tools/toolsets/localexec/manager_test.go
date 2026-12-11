package localexec

import (
	"os"
	"runtime"
	"strconv"
	"testing"
	"time"
)

func TestStatusAllConcurrentSubmit(t *testing.T) {
	for round := range 50 {
		m := &Manager{jobs: map[string]*Job{}}
		for i := range 256 {
			id := strconv.Itoa(i)
			m.jobs[id] = &Job{ID: id, status: StatusRunning}
		}

		start := make(chan struct{})
		done := make(chan struct{}, 2)
		go func() {
			<-start
			m.StatusAll()
			done <- struct{}{}
		}()
		go func() {
			<-start
			m.Submit(SubmitOptions{Command: "new"})
			done <- struct{}{}
		}()
		close(start)

		for range 2 {
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatalf("StatusAll and Submit deadlocked in round %d", round)
			}
		}
	}
}

func TestKillStatusSurvivesWait(t *testing.T) {
	tests := []struct {
		name  string
		start func(*Manager, string) error
	}{
		{name: "pipe", start: (*Manager).startCmdWithPipe},
	}
	if runtime.GOOS != "windows" {
		tests = append(tests, struct {
			name  string
			start func(*Manager, string) error
		}{name: "default", start: (*Manager).Start})
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := &Manager{jobs: map[string]*Job{}}
			id := m.Submit(SubmitOptions{
				Command: os.Args[0],
				Args:    []string{"-test.run=^TestLocalexecHelperProcess$", "--", "localexec-helper"},
			})
			if err := tc.start(m, id); err != nil {
				t.Fatalf("start helper: %v", err)
			}
			defer func() { _ = m.Kill(id) }()

			if err := m.Kill(id); err != nil {
				t.Fatalf("kill helper: %v", err)
			}

			deadline := time.Now().Add(3 * time.Second)
			for {
				st := m.Status(id)
				if st.Error != "" {
					if st.Status != StatusKilled {
						t.Fatalf("status after Wait = %q, want %q (error %q)", st.Status, StatusKilled, st.Error)
					}
					return
				}
				if time.Now().After(deadline) {
					t.Fatal("Wait did not record the helper exit")
				}
				time.Sleep(time.Millisecond)
			}
		})
	}
}

func TestLocalexecHelperProcess(t *testing.T) {
	if len(os.Args) == 0 || os.Args[len(os.Args)-1] != "localexec-helper" {
		return
	}
	time.Sleep(time.Minute)
}

func TestLocalExecCloseKillsRunningJobs(t *testing.T) {
	ts := LocalExec().(*LocalExecToolSet)
	id := ts.mgr.Submit(SubmitOptions{
		Command: os.Args[0],
		Args:    []string{"-test.run=^TestLocalexecHelperProcess$", "--", "localexec-helper"},
	})
	if err := ts.mgr.Start(id); err != nil {
		t.Fatalf("start helper: %v", err)
	}
	job := ts.mgr.get(id)
	if job == nil {
		t.Fatal("job missing after Start")
	}
	pid := ts.mgr.Status(id).PID
	if pid <= 0 {
		t.Fatalf("invalid pid %d", pid)
	}

	if err := ts.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := len(ts.mgr.StatusAll()); got != 0 {
		t.Fatalf("jobs remaining after Close = %d, want 0", got)
	}
	job.mu.Lock()
	status := job.status
	job.mu.Unlock()
	if status != StatusKilled {
		t.Fatalf("job status after Close = %q, want %q", status, StatusKilled)
	}
	// Close 返回前已等待 Wait 协程收尾，再提交启动应被拒绝
	id2 := ts.mgr.Submit(SubmitOptions{Command: os.Args[0]})
	if err := ts.mgr.Start(id2); err == nil {
		t.Fatal("Start after Close must fail")
	}
}
