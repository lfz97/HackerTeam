package session

import (
	"time"

	"trpc.group/trpc-go/trpc-agent-go/session/inmemory"
	"trpc.group/trpc-go/trpc-agent-go/session/summary"
)

// NewMemorySessionService 创建带自动摘要功能的内存会话服务。
func NewMemorySessionService(summarizer summary.SessionSummarizer) *inmemory.SessionService {
	MemSessionService := inmemory.NewSessionService(
		inmemory.WithSummarizer(summarizer),
		inmemory.WithAsyncSummaryNum(2),
		inmemory.WithSummaryQueueSize(100),
		inmemory.WithSummaryJobTimeout(600*time.Second),
	)
	return MemSessionService
}
