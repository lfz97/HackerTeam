package boot

import (
	"HackerTeam/service/engine"
	"HackerTeam/service/tui"
)

// Boot 同步完成引擎初始化并启动 TUI。
func Boot() error {
	e := engine.GetEngineService("HackerTeam")
	defer e.Shutdown()
	if err := e.Init(); err != nil {
		return err
	}
	tui.NewTui(e).Run()
	return nil
}
