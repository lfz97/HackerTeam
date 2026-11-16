package session

import (
	"time"

	"trpc.group/trpc-go/trpc-agent-go/session/inmemory"
	"trpc.group/trpc-go/trpc-agent-go/session/summary"
)

// NewMemorySessionService 创建一个基于内存的 SessionService 实例，使用自动摘要功能来管理会话上下文。
// summarizer 由调用方注入，可指向随配置代际切换的动态摘要器。
func NewMemorySessionService(summarizer summary.SessionSummarizer) *inmemory.SessionService {
	MemSessionService := inmemory.NewSessionService(
		inmemory.WithSummarizer(summarizer),
		inmemory.WithAsyncSummaryNum(2),
		inmemory.WithSummaryQueueSize(100),
		inmemory.WithSummaryJobTimeout(600*time.Second),
	)
	return MemSessionService
}
