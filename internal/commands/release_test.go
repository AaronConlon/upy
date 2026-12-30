package commands

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AaronConlon/upy/internal/config"
	"github.com/AaronConlon/upy/internal/github"
)

func createTestBundleZip(t *testing.T, dir, filename, version string) string {
	t.Helper()
	p := filepath.Join(dir, filename)
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	zw := zip.NewWriter(f)
	w, err := zw.Create("deploy.yaml")
	if err != nil {
		t.Fatal(err)
	}
	manifest := "name: test-app\nversion: " + version + "\ntype: static\n"
	if _, err := w.Write([]byte(manifest)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCheckBundleCacheNonexistent(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "bundle.zip")
	if checkBundleCache(p, "v1.0.0", false) {
		t.Fatal("不存在的文件不应复用")
	}
}

func TestCheckBundleCacheCorruptedCleansUp(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "bundle.zip")
	// 写入一个损坏的半截 zip 文件
	if err := os.WriteFile(p, []byte("PK\x03\x04corrupted-partial-data"), 0o644); err != nil {
		t.Fatal(err)
	}

	if checkBundleCache(p, "v1.0.0", false) {
		t.Fatal("损坏的 bundle 不应被复用")
	}

	// 损坏的 bundle 应被清理
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatalf("损坏的 bundle 应该已被清理，但文件依然存在: %v", err)
	}
}

func TestCheckBundleCacheVersionMismatchCleansUp(t *testing.T) {
	dir := t.TempDir()
	p := createTestBundleZip(t, dir, "bundle.zip", "v1.0.0")

	if checkBundleCache(p, "v2.0.0", false) {
		t.Fatal("版本不一致时不应复用")
	}

	// 版本不一致的旧缓存应该被清理
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatalf("版本不一致的旧 bundle 应该被清理，但依然存在: %v", err)
	}
}

func TestCheckBundleCacheValidMatch(t *testing.T) {
	dir := t.TempDir()
	p := createTestBundleZip(t, dir, "bundle.zip", "v1.0.0")

	if !checkBundleCache(p, "v1.0.0", false) {
		t.Fatal("合法且版本一致的 bundle 应成功复用")
	}

	// 合法的 bundle 应被保留
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("复用的 bundle 应该保留在磁盘上: %v", err)
	}
}

func TestCheckBundleCacheForce(t *testing.T) {
	dir := t.TempDir()
	p := createTestBundleZip(t, dir, "bundle.zip", "v1.0.0")

	if checkBundleCache(p, "v1.0.0", true) {
		t.Fatal("--force 时不应复用缓存")
	}
}

func loadTestProjectConfig(t *testing.T, yamlContent string) *config.ProjectConfig {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "deploy.yaml"), []byte(yamlContent), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.ReadProjectConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func multiResourceReleases() []github.GHRelease {
	return []github.GHRelease{
		{
			Tag:  "api-v2.1.0",
			Name: "API v2.1.0",
			Assets: []github.GHAsset{
				{ID: 1, Name: "api-linux-amd64.zip", Size: 1000},
				{ID: 2, Name: "api-checksums.txt", Size: 100},
			},
		},
		{
			Tag:        "web-v1.5.0-beta.1",
			Name:       "Web Beta",
			Prerelease: true,
			Assets: []github.GHAsset{
				{ID: 3, Name: "web-portal-v1.5.0-beta.1.zip", Size: 800},
			},
		},
		{
			Tag:  "web-v1.4.0",
			Name: "Web v1.4.0",
			Assets: []github.GHAsset{
				{ID: 4, Name: "web-portal-v1.4.0-debug.zip", Size: 900},
				{ID: 5, Name: "web-portal-v1.4.0.zip", Size: 750},
				{ID: 6, Name: "web-portal-v1.4.0.sha256", Size: 64},
			},
		},
		{
			Tag:  "desktop-v3.0.0",
			Name: "Desktop v3.0.0",
			Assets: []github.GHAsset{
				{ID: 7, Name: "desktop-macos.dmg", Size: 5000},
			},
		},
		{
			Tag:  "admin-v1.2.0",
			Name: "Admin v1.2.0",
			Assets: []github.GHAsset{
				{ID: 8, Name: "admin-console-v1.2.0.zip.enc", Size: 600},
			},
		},
	}
}

func TestFilterReleasesForProjectWithKeywordsAndExclude(t *testing.T) {
	cfg := loadTestProjectConfig(t, `name: portal
release:
  provider: github
  repository: acme/monorepo
  filter:
    include: ["web", "admin-*"]
    exclude: ["beta", "*-debug*"]
`)

	matched := filterReleasesForProject(multiResourceReleases(), cfg)
	if len(matched) != 2 {
		t.Fatalf("期望过滤后保留 2 个版本 (web-v1.4.0, admin-v1.2.0), 得到 %d: %+v", len(matched), matched)
	}
	if matched[0].Release.Tag != "web-v1.4.0" || matched[0].Asset.Name != "web-portal-v1.4.0.zip" {
		t.Fatalf("第一项不匹配: tag=%s asset=%s", matched[0].Release.Tag, matched[0].Asset.Name)
	}
	if matched[1].Release.Tag != "admin-v1.2.0" || matched[1].Asset.Name != "admin-console-v1.2.0.zip.enc" {
		t.Fatalf("第二项不匹配 (应支持 .zip.enc): tag=%s asset=%s", matched[1].Release.Tag, matched[1].Asset.Name)
	}
}

func TestFilterReleasesDropsReleasesMissingExplicitAsset(t *testing.T) {
	cfg := loadTestProjectConfig(t, `name: api-svc
release:
  provider: github
  repository: acme/monorepo
  asset: "api-linux-*.zip"
`)

	matched := filterReleasesForProject(multiResourceReleases(), cfg)
	if len(matched) != 1 || matched[0].Release.Tag != "api-v2.1.0" || matched[0].Asset.Name != "api-linux-amd64.zip" {
		t.Fatalf("期望仅保留含 api-linux-*.zip 的 api-v2.1.0, 得到: %+v", matched)
	}
}

func TestResolveLatestReleaseWithFilter(t *testing.T) {
	rels := multiResourceReleases()
	cfg := loadTestProjectConfig(t, `name: portal
release:
  provider: github
  repository: acme/monorepo
  filter:
    include: ["web"]
    exclude: ["debug"]
`)

	getLatestCalled := false
	rel, asset, err := resolveLatestRelease(
		cfg,
		func(repo string) (*github.GHRelease, error) {
			getLatestCalled = true
			return &rels[0], nil
		},
		func(repo string) ([]github.GHRelease, error) {
			return rels, nil
		},
	)
	if err != nil {
		t.Fatalf("resolveLatestRelease 失败: %v", err)
	}
	if getLatestCalled {
		t.Fatal("配置了 filter 时应通过 ListReleases 筛选，不应直接采用全局 GetLatest")
	}
	// web-v1.5.0-beta.1 为 prerelease，latest 应跳过并选中正式版 web-v1.4.0，同时排除 debug 包
	if rel.Tag != "web-v1.4.0" || asset.Name != "web-portal-v1.4.0.zip" {
		t.Fatalf("期望选中 web-v1.4.0 / web-portal-v1.4.0.zip, 得到 %s / %s", rel.Tag, asset.Name)
	}
}

func TestResolveLatestReleaseOnlyPrereleaseReturnsHint(t *testing.T) {
	rels := multiResourceReleases()
	cfg := loadTestProjectConfig(t, `name: portal
release:
  provider: github
  repository: acme/monorepo
  filter:
    include: ["beta"]
`)
	_, _, err := resolveLatestRelease(
		cfg,
		func(repo string) (*github.GHRelease, error) { return &rels[0], nil },
		func(repo string) ([]github.GHRelease, error) { return rels, nil },
	)
	if err == nil || !strings.Contains(err.Error(), "预发布") {
		t.Fatalf("期望提示存在匹配的预发布版本, 得到: %v", err)
	}
}

func TestResolveLatestReleaseWithoutFilterFallsBackWhenLatestLacksAsset(t *testing.T) {
	rels := multiResourceReleases()
	cfg := loadTestProjectConfig(t, `name: web-portal
release:
  provider: github
  repository: acme/monorepo
  asset: "web-portal-*.zip"
`)
	// 仓库全局 latest 是 api-v2.1.0（没有 web-portal-*.zip），应自动回退定位到 web-v1.4.0
	rel, asset, err := resolveLatestRelease(
		cfg,
		func(repo string) (*github.GHRelease, error) { return &rels[0], nil },
		func(repo string) ([]github.GHRelease, error) { return rels, nil },
	)
	if err != nil {
		t.Fatalf("期望自动回退成功, 得到错误: %v", err)
	}
	if rel.Tag != "web-v1.4.0" || !strings.HasPrefix(asset.Name, "web-portal-v1.4.0") {
		t.Fatalf("期望回退定位到 web-v1.4.0, 得到 %s / %s", rel.Tag, asset.Name)
	}
}
