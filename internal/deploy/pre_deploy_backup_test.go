package deploy

import (
	"archive/zip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/AaronConlon/upy/internal/state"
)

func buildStaticTestBundle(t *testing.T, dir, version string) string {
	t.Helper()
	bundlePath := filepath.Join(dir, "bundle-"+version+".zip")
	f, err := os.Create(bundlePath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	zw := zip.NewWriter(f)
	w, err := zw.Create("deploy.yaml")
	if err != nil {
		t.Fatal(err)
	}
	manifest := "name: demo\nversion: " + version + "\ntype: static\n"
	if _, err := w.Write([]byte(manifest)); err != nil {
		t.Fatal(err)
	}
	wDist, err := zw.Create("dist/index.html")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wDist.Write([]byte("<h1>" + version + "</h1>")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return bundlePath
}

func TestDeployBundlePreDeployBackupSuccessAndSkipSameVersion(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script backup test runs on unix")
	}

	root := t.TempDir()
	bundleDir := t.TempDir()

	projCfg := `name: demo
release:
  provider: github
  repository: acme/demo
backup:
  beforeDeploy: true
`
	if err := os.WriteFile(filepath.Join(root, "deploy.yaml"), []byte(projCfg), 0o644); err != nil {
		t.Fatal(err)
	}

	counterFile := filepath.Join(root, "backup-runs.txt")
	script := `#!/bin/sh
echo "run:$UPY_TARGET_VERSION" >> "` + counterFile + `"
echo "snapshot-$UPY_TARGET_VERSION" > "$UPY_BACKUP_DIR/pre-$UPY_TARGET_VERSION.bak"
`
	if err := os.WriteFile(filepath.Join(root, "backup.sh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	b1 := buildStaticTestBundle(t, bundleDir, "1.0.0")
	res, err := DeployBundle(b1, Options{Root: root})
	if err != nil {
		t.Fatalf("首次部署应成功，得到: %v", err)
	}
	if res.Skipped || res.Version != "1.0.0" {
		t.Fatalf("期望部署 1.0.0，得到 %+v", res)
	}

	// 验证备份产物生成且收到了 UPY_TARGET_VERSION
	bakData, err := os.ReadFile(filepath.Join(root, "backups", "pre-1.0.0.bak"))
	if err != nil {
		t.Fatalf("未生成部署前备份文件: %v", err)
	}
	if strings.TrimSpace(string(bakData)) != "snapshot-1.0.0" {
		t.Fatalf("备份内容不匹配: %q", string(bakData))
	}

	// 同版本不带 --force 应跳过部署，且不重复触发备份
	res2, err := DeployBundle(b1, Options{Root: root})
	if err != nil || !res2.Skipped {
		t.Fatalf("同版本应跳过，得到 res=%+v err=%v", res2, err)
	}
	runs, err := os.ReadFile(counterFile)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(runs)), "\n")
	if len(lines) != 1 {
		t.Fatalf("期望仅执行 1 次备份，实际执行 %d 次: %q", len(lines), string(runs))
	}
}

func TestDeployBundlePreDeployBackupAbortOnFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script backup test runs on unix")
	}

	root := t.TempDir()
	bundleDir := t.TempDir()

	// 先成功部署 1.0.0
	b1 := buildStaticTestBundle(t, bundleDir, "1.0.0")
	if _, err := DeployBundle(b1, Options{Root: root}); err != nil {
		t.Fatalf("基线部署 1.0.0 失败: %v", err)
	}

	// 开启 beforeDeploy (默认 abort) 并放置必定失败的备份脚本
	projCfg := `name: demo
release:
  provider: github
  repository: acme/demo
backup:
  beforeDeploy: true
`
	if err := os.WriteFile(filepath.Join(root, "deploy.yaml"), []byte(projCfg), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "backup.sh"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 部署 2.0.0 应因备份失败而中止，且不影响旧版本 1.0.0
	b2 := buildStaticTestBundle(t, bundleDir, "2.0.0")
	_, err := DeployBundle(b2, Options{Root: root})
	if err == nil || !strings.Contains(err.Error(), "部署前自动备份失败") {
		t.Fatalf("期望因部署前备份失败而中止，得到: %v", err)
	}

	st, err := state.Read(root)
	if err != nil {
		t.Fatal(err)
	}
	if st.CurrentVersion != "1.0.0" {
		t.Fatalf("中止后 state.json 应保持 1.0.0，得到 %q", st.CurrentVersion)
	}
}

func TestDeployBundlePreDeployBackupWarnOnFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script backup test runs on unix")
	}

	root := t.TempDir()
	bundleDir := t.TempDir()

	projCfg := `name: demo
release:
  provider: github
  repository: acme/demo
backup:
  beforeDeploy: true
  onFailure: warn
`
	if err := os.WriteFile(filepath.Join(root, "deploy.yaml"), []byte(projCfg), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "backup.sh"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	b2 := buildStaticTestBundle(t, bundleDir, "2.0.0")
	res, err := DeployBundle(b2, Options{Root: root})
	if err != nil {
		t.Fatalf("onFailure=warn 时备份失败应继续部署，得到: %v", err)
	}
	if res.Version != "2.0.0" {
		t.Fatalf("期望部署 2.0.0，得到 %+v", res)
	}
}
