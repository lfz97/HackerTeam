package engine

import (
	"HackerTeam/service/engine/config"
	"embed"
	"fmt"
	"io"
	"io/fs"
	stdlog "log"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"github.com/otiai10/copy"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"trpc.group/trpc-go/trpc-agent-go/log"
	mcp "trpc.group/trpc-go/trpc-mcp-go"
)

//go:embed prompts/*
var PromptFiles embed.FS

//go:embed skillsTemplates/*
var ToolSkills embed.FS

const (
	hackerTeamConfigFolder string = ".HackerTeam"
	hackerTeamConfig       string = "HackerTeam.yaml"
	hackerTeamLogFile      string = "HackerTeam.log"
	memoryDBFileName       string = "memory.db"
	sessionDBFileName      string = "session.db"
	operationRecord        string = "OperationRecord.md"
	outputDir              string = "output"
)

const skillsFolder string = "Skills"

const skillsTemplateDir = "skillsTemplates/Skills"

// bootNotice 记录启动检查期间的非致命提示。
type bootNotice struct {
	Kind string
	Text string
}

// BootEnv 保存启动期环境检查产物（路径、日志句柄与提示）。
type BootEnv struct {
	CWD                  string
	ExeDir               string // 可执行文件目录，作为 config/log/output 的资产锚点
	ConfigFolderPath     string
	HackerTeamConfigPath string
	SkillsFolderPath     string

	LogFile       *os.File
	ConfigCreated bool // 首跑新建了默认配置，需进入首次配置流程

	Notices []bootNotice
}

// Check 执行启动期路径检查、默认配置与技能目录初始化以及日志重定向。
func Check() (*BootEnv, error) {
	env := &BootEnv{}

	exePath, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("failed to get executable directory: %w", err)
	}
	env.ExeDir = filepath.Dir(exePath)

	// Getwd 失败时回退至 ExeDir，保证 CWD 非空
	env.CWD, err = os.Getwd()
	if err != nil {
		env.CWD = env.ExeDir
	}

	env.ConfigFolderPath = filepath.Join(env.ExeDir, hackerTeamConfigFolder)
	if _, err := os.Stat(env.ConfigFolderPath); err != nil {
		if !os.IsNotExist(err) {
			return nil, fmt.Errorf("failed to check config directory: %w", err)
		}
		if err := os.MkdirAll(env.ConfigFolderPath, os.ModePerm); err != nil {
			return nil, fmt.Errorf("failed to create default config directory: %w", err)
		}
		env.Notices = append(env.Notices, bootNotice{NoticeSuccess, "config folder not found, created default"})
	}

	// 尽早重定向框架日志，避免与 TUI 并发启动时污染终端
	env.redirectFrameworkLog()

	env.HackerTeamConfigPath = filepath.Join(env.ConfigFolderPath, hackerTeamConfig)
	if _, err := os.Stat(env.HackerTeamConfigPath); err != nil {
		if !os.IsNotExist(err) {
			return nil, fmt.Errorf("failed to check config file: %w", err)
		}
		fd, err := os.OpenFile(env.HackerTeamConfigPath, os.O_RDWR|os.O_CREATE, 0600)
		if err != nil {
			return nil, fmt.Errorf("failed to create default config file: %w", err)
		}
		defer fd.Close()
		cfg := strings.ReplaceAll(config.Template, "{USERID}", uuid.New().String())
		if _, err := fd.WriteString(cfg); err != nil {
			return nil, fmt.Errorf("failed to write default config file: %w", err)
		}
		env.ConfigCreated = true
	}

	if err := env.checkSkillsFolder(); err != nil {
		return nil, err
	}

	return env, nil
}

// checkSkillsFolder 仅在 Skills 目录不存在时从嵌入模板初始化，已存在时不覆盖用户删除。
func (env *BootEnv) checkSkillsFolder() error {
	skillsDir := filepath.Join(env.ConfigFolderPath, skillsFolder)
	env.SkillsFolderPath = skillsDir
	if _, err := os.Stat(skillsDir); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("failed to check %s folder: %w", skillsFolder, err)
	}
	if err := copy.Copy(skillsTemplateDir, skillsDir, copy.Options{FS: ToolSkills}); err != nil {
		return fmt.Errorf("failed to copy skill templates into %s folder: %w", skillsFolder, err)
	}
	// embedFS 文件默认只读，复制后修正权限以便用户编辑
	if err := makeSkillsWritable(skillsDir); err != nil {
		return fmt.Errorf("failed to fix %s folder permissions: %w", skillsFolder, err)
	}
	env.Notices = append(env.Notices, bootNotice{NoticeSuccess, fmt.Sprintf("%s folder not found, created default", skillsFolder)})
	return nil
}

// makeSkillsWritable 递归恢复目录与文件可写权限（避免 otiai10/copy 异步 defer chmod 时序问题）。
func makeSkillsWritable(root string) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.Chmod(path, 0o755)
		}
		return os.Chmod(path, 0o644)
	})
}

// redirectFrameworkLog 将框架与标准库日志重定向到文件，不可写时降级为丢弃以免污染 TUI。
func (env *BootEnv) redirectFrameworkLog() {
	logPath := filepath.Join(env.ConfigFolderPath, hackerTeamLogFile)
	sink := zapcore.AddSync(io.Discard)
	if logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644); err == nil {
		env.LogFile = logFile
		sink = zapcore.AddSync(logFile)
	} else {
		env.Notices = append(env.Notices, bootNotice{NoticeWarning, "log file not writable, framework logs discarded"})
	}
	encoderCfg := zapcore.EncoderConfig{
		TimeKey:        "ts",
		LevelKey:       "lvl",
		NameKey:        "name",
		CallerKey:      "caller",
		MessageKey:     "message",
		StacktraceKey:  "stacktrace",
		LineEnding:     zapcore.DefaultLineEnding,
		EncodeLevel:    zapcore.CapitalLevelEncoder,
		EncodeTime:     zapcore.RFC3339TimeEncoder,
		EncodeDuration: zapcore.SecondsDurationEncoder,
		EncodeCaller:   zapcore.ShortCallerEncoder,
	}
	core := zapcore.NewCore(
		zapcore.NewConsoleEncoder(encoderCfg),
		sink,
		zapcore.DebugLevel,
	)
	fileLogger := zap.New(core, zap.AddCaller(), zap.AddCallerSkip(1)).Sugar()
	log.Default = fileLogger
	log.ContextDefault = fileLogger

	mcp.SetDefaultLogger(fileLogger)

	stdlog.SetOutput(sink)
}
