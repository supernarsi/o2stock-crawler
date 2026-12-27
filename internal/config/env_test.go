package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadEnvWithContext_Priority(t *testing.T) {
	tmp := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(tmp); err == nil {
		tmp = resolved
	}

	// 模拟部署目录 /tmp/.../app/release/v1.2.1/o2stock-api 与源码目录 /tmp/.../src/.env
	deployRoot := filepath.Join(tmp, "app")
	releaseDir := filepath.Join(deployRoot, "release", "v1.2.1")
	srcDir := filepath.Join(tmp, "src")
	if err := os.MkdirAll(releaseDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}

	deployEnv := filepath.Join(deployRoot, "configs", ".env")
	if err := os.MkdirAll(filepath.Dir(deployEnv), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deployRoot, ".env"), []byte("TEST_CFG_KEY=legacy\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	srcEnv := filepath.Join(srcDir, ".env")
	exePath := filepath.Join(releaseDir, "o2stock-api")

	if err := os.WriteFile(deployEnv, []byte("TEST_CFG_KEY=from_deploy\nTEST_EXISTING_KEY=from_deploy\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(srcEnv, []byte("TEST_CFG_KEY=from_src\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exePath, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Run("release binary prefers configs env over cwd env and preserves existing system env", func(t *testing.T) {
		t.Setenv("TEST_CFG_KEY", "")
		os.Unsetenv("TEST_CFG_KEY")
		t.Setenv("TEST_EXISTING_KEY", "from_system")

		res, err := loadEnvWithContext("", exePath, srcDir, filepath.Join(tmp, "missing.env"))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Source != "deploy_dir" || res.Path != deployEnv {
			t.Fatalf("expected deploy_dir %s, got %+v", deployEnv, res)
		}
		if got := os.Getenv("TEST_CFG_KEY"); got != "from_deploy" {
			t.Fatalf("expected TEST_CFG_KEY=from_deploy, got %q", got)
		}
		if got := os.Getenv("TEST_EXISTING_KEY"); got != "from_system" {
			t.Fatalf("expected system env preserved, got %q", got)
		}
	})

	t.Run("current symlink resolves to configs env", func(t *testing.T) {
		current := filepath.Join(deployRoot, "current")
		if err := os.Symlink(releaseDir, current); err != nil {
			t.Fatal(err)
		}
		if got := detectDeployEnvPath(filepath.Join(current, "o2stock-api")); got != deployEnv {
			t.Fatalf("got %q, want %q", got, deployEnv)
		}
	})

	t.Run("local dev binary prefers cwd env", func(t *testing.T) {
		t.Setenv("TEST_CFG_KEY", "")
		os.Unsetenv("TEST_CFG_KEY")

		localExe := filepath.Join(tmp, "go-build", "main")
		res, err := loadEnvWithContext("", localExe, srcDir, deployEnv)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Source != "cwd" || res.Path != srcEnv {
			t.Fatalf("expected cwd %s, got %+v", srcEnv, res)
		}
		if got := os.Getenv("TEST_CFG_KEY"); got != "from_src" {
			t.Fatalf("expected TEST_CFG_KEY=from_src, got %q", got)
		}
	})

	t.Run("explicit ENV_FILE overrides all and errors if missing", func(t *testing.T) {
		t.Setenv("TEST_CFG_KEY", "")
		os.Unsetenv("TEST_CFG_KEY")

		res, err := loadEnvWithContext(srcEnv, exePath, tmp, deployEnv)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Source != "env_file" || res.Path != srcEnv {
			t.Fatalf("expected env_file %s, got %+v", srcEnv, res)
		}
		if got := os.Getenv("TEST_CFG_KEY"); got != "from_src" {
			t.Fatalf("expected TEST_CFG_KEY=from_src, got %q", got)
		}

		if _, err := loadEnvWithContext(filepath.Join(tmp, "nonexistent.env"), exePath, srcDir, deployEnv); err == nil {
			t.Fatalf("expected error for nonexistent explicit ENV_FILE")
		}
	})

	t.Run("falls back to default deploy env when cwd has no env", func(t *testing.T) {
		t.Setenv("TEST_EXISTING_KEY", "from_system")
		t.Setenv("TEST_CFG_KEY", "")
		os.Unsetenv("TEST_CFG_KEY")

		emptyCwd := filepath.Join(tmp, "empty")
		_ = os.MkdirAll(emptyCwd, 0o755)
		res, err := loadEnvWithContext("", filepath.Join(tmp, "other", "bin"), emptyCwd, deployEnv)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Source != "default_deploy" || res.Path != deployEnv {
			t.Fatalf("expected default_deploy %s, got %+v", deployEnv, res)
		}
	})
}

func TestDetectDeployEnvPath(t *testing.T) {
	for _, exe := range []string{
		"/app/o2stock/o2stock-api",
		"/app/o2stock/current/o2stock-api",
		"/app/o2stock/release/v1/o2stock-api",
	} {
		if got := detectDeployEnvPath(exe); got != "/app/o2stock/configs/.env" {
			t.Errorf("%s: got %q", exe, got)
		}
	}
}

func TestMissingDeployConfigDoesNotLoadLegacyEnv(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte("TEST_CFG_KEY=legacy\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(root, "release", "v1", "o2stock-api")
	if res, err := loadEnvWithContext("", exe, root, ""); err == nil {
		t.Fatalf("expected error for missing configs/.env, got %+v", res)
	}
}
