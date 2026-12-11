package tui

// paramMappers 汇总内置工具的展示字段顺序。展示策略属于 TUI 层，
// 引擎只透传工具调用参数与结果，不参与决定如何渲染。
//
// In/Out 为 nil 时按 JSON 实际键排序兜底；为空切片表示有意不展示任何字段。
var paramMappers = []ToolMapper{
	// 文件操作。
	{Name: "write_file", In: []string{"path"}, Out: []string{"wrote"}},
	{Name: "read_file", In: []string{"path", "start_line", "limit", "offset", "bytes"}, Out: []string{"start_line", "end_line", "total_lines", "length", "eof", "note"}},
	{Name: "edit_file", In: []string{"path"}, Out: []string{"diff"}},
	{Name: "grep", In: []string{"path", "regex"}}, // 结果为数字键（"0"~"N"），Out 留 nil 走数值排序兜底
	{Name: "delete_file", In: []string{"path"}, Out: []string{"deleted"}},
	{Name: "file_stat", In: []string{"path"}, Out: []string{"name", "size", "is_dir", "mode", "mod_time"}},
	{Name: "diff_files", In: []string{"src", "dst"}, Out: []string{"diff", "message"}},
	{Name: "list_dir", In: []string{"path"}, Out: []string{"files"}},
	{Name: "make_dir", In: []string{}, Out: []string{"created"}},
	{Name: "copy_path", In: []string{"src", "dst"}, Out: []string{"copied"}},
	{Name: "move_path", In: []string{"old_path", "new_path"}, Out: []string{"old_path", "new_path"}},
	{Name: "glob", In: []string{"regex", "root", "depth"}, Out: []string{"matches"}},
	// todo_write 入参为整份清单数组，In 留空仅展示返回的 nudge 文案。
	{Name: "todo_write", In: []string{}, Out: []string{"message"}},
	{Name: "view_image", In: []string{"path"}, Out: []string{"path", "format", "note", "failed"}},

	// 本地命令。
	{Name: "command_run", In: []string{"process", "args"}, Out: []string{"status", "exitCode", "id", "output", "message", "error", "outputFile", "totalBytes", "note"}},
	{Name: "command_status", In: []string{"id", "wait_seconds"}, Out: []string{"status", "exitCode", "id", "pid", "error", "msg", "status_all"}},
	{Name: "command_output", In: []string{"id", "stream"}, Out: []string{"id", "output", "outputFile", "totalBytes", "note"}},
	{Name: "command_intervene", In: []string{"id", "input", "signal"}, Out: []string{"id", "msg"}},
	{Name: "command_kill", In: []string{"id"}, Out: []string{"status"}},

	// 后台任务（以裸名挂载）。
	{Name: "start_task_run", In: []string{"task", "mode"}, Out: []string{"id", "status", "summary"}},
	{Name: "list_task_runs", In: []string{}, Out: []string{"runs"}},
	{Name: "get_task_run", In: []string{"id"}, Out: []string{"id", "status", "summary", "result"}},
	{Name: "cancel_task_run", In: []string{"id"}, Out: []string{"id", "status"}},
	{Name: "wait_task_run", In: []string{"id", "timeout_seconds"}, Out: []string{"id", "status", "elapsed", "note", "summary"}},
	{Name: "read_task_run_transcript", In: []string{"id", "limit"}, Out: []string{"id", "status", "child_session_id"}},
}
