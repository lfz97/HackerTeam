package observability

import (
	"context"
	"time"

	"go.opentelemetry.io/otel"
	alog "trpc.group/trpc-go/trpc-agent-go/log"
	lf "trpc.group/trpc-go/trpc-agent-go/telemetry/langfuse"
)

// shutdownTimeout 限制 Stop 同步导出尾批 span 的超时上限，防止不可达时阻塞退出。
const shutdownTimeout = 5 * time.Second

type langfuse struct {
	public   string
	secret   string
	host     string
	insecure bool
	clean    func(context.Context) error
}

// Start 启用 Langfuse trace 导出（每进程仅可调用一次，否则会重复注册 SpanProcessor）。
func (l *langfuse) Start() error {
	// 将 OTel 错误导流到框架日志，避免后台导出失败直接写 stderr 破坏 alt-screen TUI
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
		alog.Default.Warnf("langfuse telemetry: %v", err)
	}))

	opts := []lf.Option{}
	if l.host != "" {
		opts = append(opts, lf.WithHost(l.host))
	}
	if l.public != "" {
		opts = append(opts, lf.WithPublicKey(l.public))
	}
	if l.secret != "" {
		opts = append(opts, lf.WithSecretKey(l.secret))
	}
	if l.insecure {
		opts = append(opts, lf.WithInsecure())
	}
	clean, err := lf.Start(context.Background(), opts...)
	if err != nil {
		return err
	}
	l.clean = clean
	return nil
}

// Stop flush 尾批 span 并关闭导出。
func (l *langfuse) Stop() error {
	if l.clean == nil {
		return nil
	}
	// 使用独立 Background ctx，避免引擎取消态导致尾批 flush 失败
	ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	return l.clean(ctx)
}

func NewLangfuseService(public string, secret string, host string, insecure bool) *langfuse {
	return &langfuse{
		public:   public,
		secret:   secret,
		host:     host,
		insecure: insecure,
	}
}
