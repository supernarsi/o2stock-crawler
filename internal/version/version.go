package version

import "fmt"

// 构建时可通过 -ldflags 注入以下变量。
var (
	Version   = "dev"
	GitCommit = "unknown"
	BuildTime = "unknown"
)

// String 返回版本摘要字符串。
func String() string {
	return fmt.Sprintf("%s (commit=%s, built=%s)", Version, GitCommit, BuildTime)
}
