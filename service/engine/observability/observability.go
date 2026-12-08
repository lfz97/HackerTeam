package observability

// ObserverService 定义可观测后端的启停接口（Start 每进程一次，Stop 须自带超时）。
type ObserverService interface {
	Start() error
	Stop() error
}

type ServiceType string

const (
	Langfuse ServiceType = "langfuse"
)

// NewObservabilityService 按类型构造观测服务，未知类型返回 nil。
func NewObservabilityService(service ServiceType, public string, secret string, host string, insecure bool) ObserverService {
	switch service {
	case Langfuse:
		return NewLangfuseService(public, secret, host, insecure)
	default:
		return nil
	}
}
