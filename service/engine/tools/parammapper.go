package tools

import (
	functionTools "HackerTeam/service/engine/tools/functions"
	localexec "HackerTeam/service/engine/tools/toolsets/localexec"
)

type ParamMapper struct {
	Name string
	In   []string
	Out  []string
}
type Mappers []*ParamMapper

func (m *Mappers) AddMapping(Name string, In []string, Out []string) {
	mapping := ParamMapper{
		Name: Name,
		In:   In,
		Out:  Out,
	}
	*m = append(*m, &mapping)
}
func GetParamMapper() *Mappers {
	mappers_p := &Mappers{}
	functionTools.InjectMapper(mappers_p)
	localexec.InjectMapper(mappers_p)
	injectTaskRunMapper(mappers_p)
	return mappers_p
}

// injectTaskRunMapper 注册框架 taskrun 工具的参数与输出映射（以裸名通过 WithTools 挂载）。
func injectTaskRunMapper(m *Mappers) {
	m.AddMapping("start_task_run", []string{"task", "mode"}, []string{"id", "status", "summary"})
	m.AddMapping("list_task_runs", []string{}, []string{"runs"})
	m.AddMapping("get_task_run", []string{"id"}, []string{"id", "status", "summary", "result"})
	m.AddMapping("cancel_task_run", []string{"id"}, []string{"id", "status"})
	m.AddMapping("wait_task_run", []string{"id", "timeout_seconds"}, []string{"id", "status", "elapsed", "note", "summary"})
	m.AddMapping("read_task_run_transcript", []string{"id", "limit"}, []string{"id", "status", "child_session_id"})
}
