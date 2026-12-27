package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/joho/godotenv"
)

const defaultDeployRoot = "/app/o2stock"

// DefaultDeployEnvPath 服务器生产部署固定配置文件路径。
const DefaultDeployEnvPath = defaultDeployRoot + "/configs/.env"

// EnvLoadResult 描述本次环境变量文件加载结果。
type EnvLoadResult struct {
	Path   string // 实际加载的 .env 文件路径；为空表示未加载任何文件（仅使用系统环境变量）
	Source string // 来源说明：env_file / deploy_dir / cwd / default_deploy / none
}

// LoadEnv 按确定优先级加载运行时环境变量（不会覆盖已存在的系统环境变量）：
//  1. 显式指定的 ENV_FILE（若配置但文件不可读则返回错误）
//  2. 若当前可执行文件位于部署目录（如 /app/o2stock/release/<ver>/<bin> 或 /app/o2stock/<bin>），
//     只加载部署目录下的 configs/.env，避免误读旧配置或开发配置
//  3. 当前工作目录 ./.env（本地开发）
//  4. 本地未找到配置时兜底使用 /app/o2stock/configs/.env
//
// 此外会保留 LoadEmbedded() 兼容兜底（不再由构建脚本主动注入，默认为空）。
func LoadEnv() (EnvLoadResult, error) {
	exePath, _ := os.Executable()
	cwd, _ := os.Getwd()
	res, err := loadEnvWithContext(os.Getenv("ENV_FILE"), exePath, cwd, DefaultDeployEnvPath)
	// 兼容旧的编译期嵌入方式（仅补齐尚未设置的变量）
	LoadEmbedded()
	return res, err
}

func loadEnvWithContext(explicitEnvFile, exePath, cwd, defaultDeployPath string) (EnvLoadResult, error) {
	if explicit := strings.TrimSpace(explicitEnvFile); explicit != "" {
		if err := godotenv.Load(explicit); err != nil {
			return EnvLoadResult{}, fmt.Errorf("load ENV_FILE %q: %T", explicit, err)
		}
		return EnvLoadResult{Path: explicit, Source: "env_file"}, nil
	}

	if deployEnv := detectDeployEnvPath(exePath); deployEnv != "" {
		if err := godotenv.Load(deployEnv); err != nil {
			return EnvLoadResult{}, fmt.Errorf("load deploy env file %q: %T", deployEnv, err)
		}
		return EnvLoadResult{Path: deployEnv, Source: "deploy_dir"}, nil
	}

	type candidate struct {
		path   string
		source string
	}
	candidates := make([]candidate, 0, 2)
	if cwd != "" {
		candidates = append(candidates, candidate{path: filepath.Join(cwd, ".env"), source: "cwd"})
	}
	if defaultDeployPath != "" {
		candidates = append(candidates, candidate{path: defaultDeployPath, source: "default_deploy"})
	}

	seen := make(map[string]struct{}, len(candidates))
	for _, c := range candidates {
		clean := filepath.Clean(c.path)
		if _, ok := seen[clean]; ok {
			continue
		}
		seen[clean] = struct{}{}

		info, err := os.Stat(clean)
		if err != nil || info.IsDir() {
			continue
		}
		if err := godotenv.Load(clean); err != nil {
			return EnvLoadResult{}, fmt.Errorf("load env file %q: %T", clean, err)
		}
		return EnvLoadResult{Path: clean, Source: c.source}, nil
	}

	return EnvLoadResult{Source: "none"}, nil
}

// detectDeployEnvPath 根据可执行文件真实路径推导部署配置路径，独立于启动时的工作目录。
func detectDeployEnvPath(exePath string) string {
	if strings.TrimSpace(exePath) == "" {
		return ""
	}
	resolved := exePath
	if eval, err := filepath.EvalSymlinks(exePath); err == nil && eval != "" {
		resolved = eval
	}
	resolved = filepath.Clean(resolved)
	dir := filepath.Dir(resolved)

	parent := filepath.Dir(dir)
	switch {
	case filepath.Base(parent) == "release": // <root>/release/<version>/<bin>
		return filepath.Join(filepath.Dir(parent), "configs", ".env")
	case filepath.Base(dir) == "current": // <root>/current/<bin>
		return filepath.Join(parent, "configs", ".env")
	case dir == defaultDeployRoot || strings.HasPrefix(dir, defaultDeployRoot+string(filepath.Separator)):
		return DefaultDeployEnvPath
	default:
		return ""
	}
}
