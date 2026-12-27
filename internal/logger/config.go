package logger

import (
	"log/slog"
	"os"
	"strings"
)

// Sink 模式常量。
const (
	SinkAuto     = "auto"
	SinkJournald = "journald"
	SinkStdout   = "stdout"
)

// Format 模式常量（仅 stdout 模式生效）。
const (
	FormatText = "text"
	FormatJSON = "json"
)

// Config 日志模块配置。
type Config struct {
	App        string     // 程序标识（写入 journald 的 SYSLOG_IDENTIFIER）
	Version    string     // 构建版本号（写入 APP_VERSION）
	Level      slog.Level // 最低日志级别
	Sink       string     // 输出目标：auto / journald / stdout
	Format     string     // stdout 格式：text / json
	AddSource  bool       // 是否附带源码文件与行号
	AlsoStderr bool       // journald 模式下是否同时镜像输出到 stderr
	alsoSet    bool       // LOG_ALSO_STDERR 是否显式设置
}

// LoadConfigFromEnv 从环境变量加载日志配置。
//
// 支持环境变量：
//   - LOG_LEVEL: debug | info | warn | error（默认 info；未设置且 DEBUG=true 时为 debug）
//   - LOG_SINK: auto | journald | stdout（默认 auto）
//   - LOG_FORMAT: text | json（默认 text）
//   - LOG_ADD_SOURCE: true | false（默认 false）
//   - LOG_ALSO_STDERR: true | false（默认在交互式终端为 true，非终端为 false）
func LoadConfigFromEnv(app, appVersion string) Config {
	level := parseLevel(os.Getenv("LOG_LEVEL"), strings.EqualFold(strings.TrimSpace(os.Getenv("DEBUG")), "true"))

	sink := strings.ToLower(strings.TrimSpace(os.Getenv("LOG_SINK")))
	switch sink {
	case SinkJournald, SinkStdout, SinkAuto:
	default:
		sink = SinkAuto
	}

	format := strings.ToLower(strings.TrimSpace(os.Getenv("LOG_FORMAT")))
	if format != FormatJSON {
		format = FormatText
	}

	addSource := strings.EqualFold(strings.TrimSpace(os.Getenv("LOG_ADD_SOURCE")), "true")

	alsoRaw, alsoSet := os.LookupEnv("LOG_ALSO_STDERR")
	alsoStderr := strings.EqualFold(strings.TrimSpace(alsoRaw), "true")

	return Config{
		App:        app,
		Version:    appVersion,
		Level:      level,
		Sink:       sink,
		Format:     format,
		AddSource:  addSource,
		AlsoStderr: alsoStderr,
		alsoSet:    alsoSet,
	}
}

func parseLevel(raw string, debug bool) slog.Level {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return slog.LevelDebug
	case "info":
		return slog.LevelInfo
	case "warn", "warning":
		return slog.LevelWarn
	case "error", "err":
		return slog.LevelError
	default:
		if debug {
			return slog.LevelDebug
		}
		return slog.LevelInfo
	}
}
