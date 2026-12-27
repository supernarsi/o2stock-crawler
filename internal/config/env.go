package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/joho/godotenv"
)

// DefaultDeployEnvPath 服务器生产部署固定配置文件路径。
const DefaultDeployEnvPath = "/app/o2stock/.env"

// EnvLoadResult 描述本次环境变量文件加载结果。
type EnvLoadResult struct {
	Path   string // 实际加载的 .env 文件路径；为空表示未加载任何文件（仅使用系统环境变量）
	Source string // 来源说明：env_file / deploy_dir / cwd / default_deploy / none
}

// LoadEnv 按确定优先级加载运行时环境变量（不会覆盖已存在的系统环境变量）：
//  1. 显式指定的 ENV_FILE（若配置但文件不可读则返回错误）
//  2. 若当前可执行文件位于部署目录（如 /app/o2stock/release/<ver>/<bin> 或 /app/o2stock/<bin>），
//     优先加载归属部署目录下的 .env，避免在源码目录手动运行线上二进制时误读开发 .env
//  3. 当前工作目录 ./.env（本地开发）
//  4. 兜底路径 /app/o2stock/.env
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
			return EnvLoadResult{}, fmt.Errorf("load ENV_FILE %q: %w", explicit, err)
		}
		return EnvLoadResult{Path: explicit, Source: "env_file"}, nil
	}

	type candidate struct {
		path   string
		source string
	}
	candidates := make([]candidate, 0, 3)

	if deployEnv := detectDeployEnvPath(exePath); deployEnv != "" {
		candidates = append(candidates, candidate{path: deployEnv, source: "deploy_dir"})
	}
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
			return EnvLoadResult{}, fmt.Errorf("load env file %q: %w", clean, err)
		}
		return EnvLoadResult{Path: clean, Source: c.source}, nil
	}

	return EnvLoadResult{Source: "none"}, nil
}

// detectDeployEnvPath 根据可执行文件真实路径推导所属部署根目录的 .env。
// 支持以下结构：
//   - <deploy_root>/release/<version>/<binary> -> <deploy_root>/.env
//   - <deploy_root>/current/<binary>           -> <deploy_root>/.env
//   - /app/o2stock/<binary>                    -> /app/o2stock/.env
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

	// 情况 1：<deploy_root>/release/<version>/<bin>
	parent := filepath.Dir(dir)
	if filepath.Base(parent) == "release" {
		root := filepath.Dir(parent)
		candidate := filepath.Join(root, ".env")
		if fileExists(candidate) {
			return candidate
		}
	}

	// 情况 2：<deploy_root>/current/<bin>
	if filepath.Base(dir) == "current" {
		root := filepath.Dir(dir)
		candidate := filepath.Join(root, ".env")
		if fileExists(candidate) {
			return candidate
		}
	}

	// 情况 3：位于 /app/o2stock 目录下
	defaultDir := filepath.Dir(DefaultDeployEnvPath)
	if dir == defaultDir || strings.HasPrefix(dir, defaultDir+string(filepath.Separator)) {
		if fileExists(DefaultDeployEnvPath) {
			return DefaultDeployEnvPath
		}
	}

	return ""
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
