package analysis

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/AaronConlon/upy/internal/state"
)

func TestCollectorCalculateSizeNoSymlinkDoubleCount(t *testing.T) {
	tmpDir := t.TempDir()

	// 1. 创建真实文件
	targetFile := filepath.Join(tmpDir, "target.bin")
	data := make([]byte, 1024*10) // 10 KB
	if err := os.WriteFile(targetFile, data, 0o644); err != nil {
		t.Fatalf("failed to write target file: %v", err)
	}

	// 2. 创建指向该文件的软链
	linkPath := filepath.Join(tmpDir, "link.bin")
	if err := os.Symlink(targetFile, linkPath); err != nil {
		t.Fatalf("failed to create symlink: %v", err)
	}

	total := calculateSize(tmpDir)
	// targetFile 是 10240 字节，linkPath 是软链（大小为 targetFile 路径长度，几个到几十字节）
	// 如果跟随了软链，大小会是 20480 + 额外开销
	if total >= 20000 {
		t.Fatalf("expected calculateSize to NOT follow symlink, but got %d bytes", total)
	}
	if total < 10240 {
		t.Fatalf("expected at least 10240 bytes, got %d", total)
	}
}

func TestCollectProjectFullStructure(t *testing.T) {
	projDir := t.TempDir()

	// 1. 创建 releases/v1.0.0 (活跃) 与 releases/v0.9.0 (旧版)
	v1Dir := filepath.Join(projDir, "releases", "v1.0.0")
	v09Dir := filepath.Join(projDir, "releases", "v0.9.0")
	if err := os.MkdirAll(v1Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(v09Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(v1Dir, "app.bin"), make([]byte, 4000), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(v09Dir, "app.bin"), make([]byte, 2000), 0o644); err != nil {
		t.Fatal(err)
	}

	// 2. 创建 current 软链接指向 v1.0.0
	currentLink := filepath.Join(projDir, "current")
	if err := os.Symlink(filepath.Join("releases", "v1.0.0"), currentLink); err != nil {
		t.Fatal(err)
	}

	// 3. 创建 bundles/ 与 backups/
	bundlesDir := filepath.Join(projDir, "bundles")
	backupsDir := filepath.Join(projDir, "backups")
	_ = os.MkdirAll(bundlesDir, 0o755)
	_ = os.MkdirAll(backupsDir, 0o755)
	_ = os.WriteFile(filepath.Join(bundlesDir, "bundle.zip"), make([]byte, 1500), 0o644)
	_ = os.WriteFile(filepath.Join(backupsDir, "backup.tar.gz"), make([]byte, 800), 0o644)

	// 4. 创建 state.json
	deployTime := "2026-10-19T10:00:00Z"
	st := state.State{
		CurrentVersion:  "v1.0.0",
		PreviousVersion: "v0.9.0",
		DeployedAt:      deployTime,
		Type:            "system",
		UnitName:        "upy-demo.service",
		Status:          "active",
	}
	stData, _ := json.Marshal(st)
	_ = os.WriteFile(filepath.Join(projDir, "state.json"), stData, 0o644)

	// 5. 执行收集
	pa := CollectProject("demo-project", projDir)

	if pa.Name != "demo-project" {
		t.Errorf("expected name demo-project, got %s", pa.Name)
	}
	if pa.Type != "system" {
		t.Errorf("expected type system, got %s", pa.Type)
	}
	if pa.CurrentVersion != "v1.0.0" {
		t.Errorf("expected currentVersion v1.0.0, got %s", pa.CurrentVersion)
	}
	if pa.DeployedAt == nil || pa.DeployedAt.Format(time.RFC3339) != deployTime {
		t.Errorf("expected deployedAt %s, got %v", deployTime, pa.DeployedAt)
	}
	if pa.ActiveBytes < 4000 {
		t.Errorf("expected activeBytes >= 4000, got %d", pa.ActiveBytes)
	}
	if pa.OldReleaseBytes < 2000 {
		t.Errorf("expected oldReleaseBytes >= 2000, got %d", pa.OldReleaseBytes)
	}
	if pa.BundlesBytes < 1500 {
		t.Errorf("expected bundlesBytes >= 1500, got %d", pa.BundlesBytes)
	}
	if pa.BackupsBytes < 800 {
		t.Errorf("expected backupsBytes >= 800, got %d", pa.BackupsBytes)
	}

	// 验证没有穿透 current 导致 ActiveBytes 被算入两次
	if pa.TotalBytes >= 12000 {
		t.Errorf("totalBytes %d indicates symlink double-counting occurred", pa.TotalBytes)
	}
}

func TestCollectProjectMissingDirectory(t *testing.T) {
	pa := CollectProject("missing-proj", "/path/to/non/existent/dir/xyz")
	if !pa.IsMissingRoot {
		t.Errorf("expected IsMissingRoot to be true")
	}
	if pa.Status != "missing" {
		t.Errorf("expected Status to be missing, got %s", pa.Status)
	}
	if pa.TotalBytes != 0 {
		t.Errorf("expected TotalBytes to be 0, got %d", pa.TotalBytes)
	}
}

func TestCollectAllPreservesAllRegisteredAndDiscoversSubdirs(t *testing.T) {
	tmpHome := t.TempDir()
	cfgPath := filepath.Join(tmpHome, "config.yaml")
	t.Setenv("UPY_CONFIG", cfgPath)

	workspace := t.TempDir()

	// 1. 已登记项目 A（正常，有 deploy.yaml）
	projA := filepath.Join(workspace, "proj-a")
	_ = os.MkdirAll(projA, 0o755)
	_ = os.WriteFile(filepath.Join(projA, "deploy.yaml"), []byte("name: app\nrelease:\n  provider: github\n  repository: org/app\n"), 0o644)

	// 2. 已登记项目 B（与 A 同名但不同目录，且无 deploy.yaml 仅有 state.json）
	projB := filepath.Join(workspace, "proj-b")
	_ = os.MkdirAll(projB, 0o755)
	stB, _ := json.Marshal(state.State{CurrentVersion: "v1.0.0", Type: "static", Status: "active"})
	_ = os.WriteFile(filepath.Join(projB, "state.json"), stB, 0o644)

	// 3. 已登记但目录丢失的项目 C
	projMissing := filepath.Join(workspace, "proj-missing")

	// 4. 未登记但在父目录下的项目 D（有合法 deploy.yaml）
	projD := filepath.Join(workspace, "proj-d")
	_ = os.MkdirAll(projD, 0o755)
	_ = os.WriteFile(filepath.Join(projD, "deploy.yaml"), []byte("name: unregistered-d\nrelease:\n  provider: github\n  repository: org/d\n"), 0o644)

	// 5. 普通非 upy 目录（含无关 deploy.yaml），不应被父目录扫描误收
	nonUpy := filepath.Join(workspace, "random-repo")
	_ = os.MkdirAll(nonUpy, 0o755)
	_ = os.WriteFile(filepath.Join(nonUpy, "deploy.yaml"), []byte("kind: Deployment\n"), 0o644)

	cfgYAML := "projects:\n" +
		"  - name: app\n    root: " + projA + "\n" +
		"  - name: app\n    root: " + projB + "\n" +
		"  - name: gone\n    root: " + projMissing + "\n"
	if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := CollectAll(workspace)
	if err != nil {
		t.Fatalf("CollectAll failed: %v", err)
	}

	byRoot := make(map[string]ProjectAnalysis, len(got))
	for _, p := range got {
		byRoot[p.Root] = p
	}

	if len(got) != 4 {
		t.Fatalf("expected 4 projects (proj-a, proj-b, proj-missing, proj-d), got %d: %+v", len(got), got)
	}
	if _, ok := byRoot[projA]; !ok {
		t.Errorf("missing registered project A (%s)", projA)
	}
	if _, ok := byRoot[projB]; !ok {
		t.Errorf("missing same-name bundle-only project B (%s)", projB)
	}
	if p, ok := byRoot[projMissing]; !ok || !p.IsMissingRoot || p.Status != "missing" {
		t.Errorf("expected missing-root project C to be reported, got %+v", p)
	}
	if p, ok := byRoot[projD]; !ok || p.Name != "unregistered-d" {
		t.Errorf("expected unregistered subdir project D to be discovered, got %+v", p)
	}
	if _, ok := byRoot[nonUpy]; ok {
		t.Errorf("expected non-upy directory %s to be ignored", nonUpy)
	}

	// 确认 config.yaml 未被只读分析修改或删条目
	rawCfg, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(rawCfg) != cfgYAML {
		t.Errorf("expected CollectAll to be read-only and preserve config.yaml")
	}
}

func TestCollectAllUsesLiveDeployYAMLName(t *testing.T) {
	tmpHome := t.TempDir()
	cfgPath := filepath.Join(tmpHome, "config.yaml")
	t.Setenv("UPY_CONFIG", cfgPath)

	projDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(projDir, "deploy.yaml"), []byte("name: renamed-app\nrelease:\n  provider: github\n  repository: org/app\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfgYAML := "projects:\n  - name: old-app\n    root: " + projDir + "\n"
	if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := CollectAll("")
	if err != nil {
		t.Fatalf("CollectAll failed: %v", err)
	}
	if len(got) != 1 || got[0].Name != "renamed-app" {
		t.Fatalf("expected live deploy.yaml name 'renamed-app', got %+v", got)
	}

	// analysis 仍保持只读，不修改 config.yaml
	rawCfg, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(rawCfg) != cfgYAML {
		t.Errorf("expected CollectAll not to mutate config.yaml")
	}
}
