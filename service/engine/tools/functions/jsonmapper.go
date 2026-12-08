package functionTools

type Mappers interface {
	AddMapping(Name string, In []string, Out []string)
}

func InjectMapper(m Mappers) {
	m.AddMapping(writeFileToolName, []string{"path"}, []string{"wrote"})
	m.AddMapping(readFileToolName, []string{"path", "start_line", "limit", "offset", "bytes"}, []string{"start_line", "end_line", "total_lines", "length", "eof", "note"})
	m.AddMapping(editFileToolName, []string{"path"}, []string{"diff"})
	// Out 传 nil 走渲染兜底：对数字键按自然序每条一行输出
	m.AddMapping(grepToolName, []string{"path", "regex"}, nil)
	m.AddMapping(deleteFileToolName, []string{"path"}, []string{"deleted"})
	m.AddMapping(fileStatToolName, []string{"path"}, []string{"name", "size", "is_dir", "mode", "mod_time"})
	m.AddMapping(diffFilesToolName, []string{"src", "dst"}, []string{"diff", "message"})
	// list_dir/glob 的值是"JSON 套 JSON"（数组字符串），渲染层会展开成每元素一行
	m.AddMapping(listDirToolName, []string{"path"}, []string{"files"})
	m.AddMapping(makeDirToolName, []string{}, []string{"created"})
	m.AddMapping(copyPathToolName, []string{"src", "dst"}, []string{"copied"})
	m.AddMapping(movePathToolName, []string{"old_path", "new_path"}, []string{"old_path", "new_path"})
	m.AddMapping(globToolName, []string{"regex", "root", "depth"}, []string{"matches"})
	// todo_write 入参为整份 JSON 清单数组，仅展示返回的 message 文案
	m.AddMapping(todoWriteToolName, []string{}, []string{"message"})
	m.AddMapping(ViewImageToolName, []string{"path"}, []string{"path", "format", "note", "failed"})
}
