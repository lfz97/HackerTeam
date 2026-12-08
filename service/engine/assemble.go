package engine

import (
	"HackerTeam/service/engine/config"
	"HackerTeam/service/engine/memory"
	"HackerTeam/service/engine/session"
	functionTools "HackerTeam/service/engine/tools/functions"
	"HackerTeam/service/engine/tools/toolsets/localexec"
	"context"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	framesession "trpc.group/trpc-go/trpc-agent-go/session"
	"trpc.group/trpc-go/trpc-agent-go/session/summary"
	"trpc.group/trpc-go/trpc-agent-go/tool"
)

// assembleConfig 加载配置文件到引擎。
func (e *Engine) assembleConfig() error {
	cfg, err := config.LoadConfig(e.HackerTeamConfigPath)
	if err != nil {
		return fmt.Errorf("failed to load config file: %w", err)
	}
	e.config.replace(cfg)
	return nil
}

// summarizerResolver 返回按当前配置快照构造摘要器的回调，使热重载无需重建 SessionService。
func (e *Engine) summarizerResolver() func(context.Context, *framesession.Session) (summary.SessionSummarizer, error) {
	return func(context.Context, *framesession.Session) (summary.SessionSummarizer, error) {
		return session.NewSummarizer(e.config.snapshot().Model, e), nil
	}
}

// buildSessionService 构建按 CWD 归属的 SQLite 会话服务，不可用时降级为内存服务。
func (e *Engine) buildSessionService() framesession.Service {
	dbPath := filepath.Join(e.CWD, hackerTeamConfigFolder, sessionDBFileName)
	summarizer := summary.NewDynamicSummarizer(e.summarizerResolver())

	svc, err := session.NewSQLiteSessionService(dbPath, summarizer)
	if err == nil {
		return svc
	}

	// 使用 os.Stat 判定目录缺失，因为 go-sqlite3 的 CantOpen 错误不保证匹配 fs.ErrNotExist
	if _, statErr := os.Stat(filepath.Dir(dbPath)); os.IsNotExist(statErr) {
		if mkErr := os.MkdirAll(filepath.Dir(dbPath), os.ModePerm); mkErr != nil {
			e.setNotice(NoticeWarning, fmt.Sprintf(
				"sqlite session db directory create failed (%v), fallback to in-memory session service", mkErr))
			return session.NewMemorySessionService(summarizer)
		}
		svc, err = session.NewSQLiteSessionService(dbPath, summarizer)
		if err == nil {
			return svc
		}
	}

	e.setNotice(NoticeWarning, fmt.Sprintf(
		"sqlite session service failed (%v), fallback to in-memory session service", err))
	return session.NewMemorySessionService(summarizer)
}

// buildMemoryService 初始化 SQLite 记忆服务。
func (e *Engine) buildMemoryService() error {
	memoryService, err := memory.NewSQLiteMemoryService(filepath.Join(e.ConfigFolderPath, memoryDBFileName))
	if err != nil {
		return fmt.Errorf("failed to initialize sqlite memory service: %w", err)
	}
	e.SqliteMemoryService = memoryService
	return nil
}

// buildBuiltinAssets 初始化内置文件工具与全进程共享的 localexec 作业表。
func (e *Engine) buildBuiltinAssets() {
	tools := []tool.Tool{}
	tools = append(tools, functionTools.GetFileSystemTools()...)
	tools = append(tools, functionTools.GetFileOperationsTools()...)

	e.builtinTools = tools
	e.execToolSet = localexec.LocalExec()
}

// buildPrompts 渲染环境上下文与共享共识提示词模板。
func (e *Engine) buildPrompts() {
	envPrompt_b, _ := PromptFiles.ReadFile("prompts/common/env.md")
	prompt := string(envPrompt_b)
	// {{DATE}} 与 {{CWD}} 由 BeforeModel 状态栏按次刷新，不写入静态环境提示词
	zone, _ := time.Now().Zone()
	prompt = strings.ReplaceAll(prompt, "{{TIMEZONE}}", fmt.Sprintf("%s (%s)", time.Now().Location().String(), zone))

	prompt = strings.ReplaceAll(prompt, "{{OSTYPE}}", runtime.GOOS)

	prompt = strings.ReplaceAll(prompt, "{{AARCH}}", runtime.GOARCH)

	homeDir, _ := os.UserHomeDir()
	prompt = strings.ReplaceAll(prompt, "{{HOME}}", homeDir)

	prompt = strings.ReplaceAll(prompt, "{{TMPDIR}}", os.TempDir())

	u, _ := user.Current()
	prompt = strings.ReplaceAll(prompt, "{{CURRENTUSER}}", u.Username)

	hostName, _ := os.Hostname()
	prompt = strings.ReplaceAll(prompt, "{{HOSTNAME}}", hostName)

	prompt = strings.ReplaceAll(prompt, "{{CONFIGPATH}}", e.ConfigFolderPath)

	prompt = strings.ReplaceAll(prompt, "{{HackerTeamConfig}}", hackerTeamConfig)
	prompt = strings.ReplaceAll(prompt, "{{HackerTeamLogFile}}", hackerTeamLogFile)

	// 输出目录锚定 ExeDir，与 localexec/tooloutput 保持一致
	now := time.Now().Format("20060102150405")
	outDir := filepath.Join(e.ExeDir, outputDir, now)
	prompt = strings.ReplaceAll(prompt, "{{OUTPUTDIR}}", outDir)
	// 超限命令输出落在全局 tool-outputs，不随每次运行的时间戳目录变化
	prompt = strings.ReplaceAll(prompt, "{{SPILLDIR}}", filepath.Join(e.ExeDir, outputDir, toolOutputDir))

	e.EnvPrompt = prompt
	e.OutputDir = outDir

	cmdExecBytes, _ := PromptFiles.ReadFile("prompts/common/command_execution.md")
	e.CommandExecutionPrompt = string(cmdExecBytes)

	vulnConsensusBytes, _ := PromptFiles.ReadFile("prompts/common/vuln_consensus.md")
	e.VulnConsensusPrompt = string(vulnConsensusBytes)

	toolConsensusBytes, _ := PromptFiles.ReadFile("prompts/common/output_consensus.md")
	e.OutputConsensusPrompt = string(toolConsensusBytes)
}
