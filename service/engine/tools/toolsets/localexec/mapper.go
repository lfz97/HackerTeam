package localexec

const (
	runToolName       = "command_run"
	statusToolName    = "command_status"
	outputToolName    = "command_output"
	interveneToolName = "command_intervene"
	killToolName      = "command_kill"
)

// Mappers 定义字段映射注册接口，避免跨包循环依赖。
type Mappers interface {
	AddMapping(Name string, In []string, Out []string)
}

// InjectMapper 注册 localexec 各工具的参数/结果提取字段。
func InjectMapper(m Mappers) {
	m.AddMapping(runToolName, []string{"process", "args"}, []string{"status", "exitCode", "id", "output"})
	m.AddMapping(statusToolName, []string{"id"}, []string{"status", "exitCode", "id", "pid", "status_all"})
	m.AddMapping(outputToolName, []string{"id"}, []string{"id", "output", "note", "outputFile"})
	m.AddMapping(interveneToolName, []string{"id", "signal"}, []string{"msg"})
	m.AddMapping(killToolName, []string{"id"}, []string{"status"})
}
