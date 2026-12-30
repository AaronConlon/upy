package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadProjectConfigBundlesKeep(t *testing.T) {
	tests := []struct {
		name        string
		yaml        string
		wantKeep    int
		wantErrText string
	}{
		{
			name: "默认缺省为 3",
			yaml: `name: my-app
release:
  provider: github
  repository: acme/my-app
`,
			wantKeep: 3,
		},
		{
			name: "显式配置 bundles.keep: 5",
			yaml: `name: my-app
release:
  provider: github
  repository: acme/my-app
bundles:
  keep: 5
`,
			wantKeep: 5,
		},
		{
			name: "显式配置 bundles: 4 (直接写整数)",
			yaml: `name: my-app
release:
  provider: github
  repository: acme/my-app
bundles: 4
`,
			wantKeep: 4,
		},
		{
			name: "单数形式 bundle.keep: 2",
			yaml: `name: my-app
release:
  provider: github
  repository: acme/my-app
bundle:
  keep: 2
`,
			wantKeep: 2,
		},
		{
			name: "边界值 keep: 0",
			yaml: `name: my-app
release:
  provider: github
  repository: acme/my-app
bundles:
  keep: 0
`,
			wantKeep: 0,
		},
		{
			name: "边界值 keep: 100",
			yaml: `name: my-app
release:
  provider: github
  repository: acme/my-app
bundles:
  keep: 100
`,
			wantKeep: 100,
		},
		{
			name: "非法负数 keep: -1 报错",
			yaml: `name: my-app
release:
  provider: github
  repository: acme/my-app
bundles:
  keep: -1
`,
			wantErrText: "bundles.keep 必须在 0 到 100 之间 (当前为 -1)",
		},
		{
			name: "非法超限 keep: 101 报错",
			yaml: `name: my-app
release:
  provider: github
  repository: acme/my-app
bundles:
  keep: 101
`,
			wantErrText: "bundles.keep 必须在 0 到 100 之间 (当前为 101)",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			err := os.WriteFile(filepath.Join(dir, "deploy.yaml"), []byte(tt.yaml), 0o644)
			if err != nil {
				t.Fatalf("写入测试配置失败: %v", err)
			}

			cfg, err := ReadProjectConfig(dir)
			if tt.wantErrText != "" {
				if err == nil {
					t.Fatalf("期望报错包含 %q，但实际未报错", tt.wantErrText)
				}
				if !filepathContains(err.Error(), tt.wantErrText) {
					t.Fatalf("错误信息不匹配: 期望包含 %q, 得到 %q", tt.wantErrText, err.Error())
				}
				return
			}

			if err != nil {
				t.Fatalf("读取配置失败: %v", err)
			}
			if got := cfg.BundlesKeep(); got != tt.wantKeep {
				t.Fatalf("BundlesKeep() 结果不匹配: 期望 %d, 得到 %d", tt.wantKeep, got)
			}
		})
	}
}

func filepathContains(s, sub string) bool {
	return filepath.Clean(s) != "" && (len(sub) == 0 || (len(s) >= len(sub) && (s == sub || searchSubstr(s, sub))))
}

func searchSubstr(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestReadProjectConfigWebhook(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "deploy.yaml")
	raw := []byte(`name: my-app
release:
  provider: github
  repository: acme/my-app
webhook:
  secret: "secret-xyz-888"
`)
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := ReadProjectConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.InboundSecret() != "secret-xyz-888" {
		t.Fatalf("InboundSecret() 不匹配: 期望 secret-xyz-888, 得到 %q", cfg.InboundSecret())
	}

	var nilCfg *ProjectConfig
	if nilCfg.InboundSecret() != "" {
		t.Fatalf("nilCfg.InboundSecret() 应该为空")
	}
}

func TestReadProjectConfigCrypto(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "deploy.yaml")
	raw := []byte(`name: my-app
release:
  provider: github
  repository: acme/my-app
crypto:
  password: "  my-secret-pass-999  "
`)
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := ReadProjectConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.CryptoPassword() != "my-secret-pass-999" {
		t.Fatalf("CryptoPassword() 未按预期去除首尾空格: 期望 %q, 得到 %q", "my-secret-pass-999", cfg.CryptoPassword())
	}

	var nilCfg *ProjectConfig
	if nilCfg.CryptoPassword() != "" {
		t.Fatalf("nilCfg.CryptoPassword() 应该为空")
	}
}

func TestReadProjectConfigBackupBeforeDeploy(t *testing.T) {
	tests := []struct {
		name           string
		yaml           string
		wantBefore     bool
		wantOnFailure  string
		wantErrContain string
	}{
		{
			name: "默认关闭 beforeDeploy",
			yaml: `name: my-app
release:
  provider: github
  repository: acme/my-app
`,
			wantBefore:    false,
			wantOnFailure: "abort",
		},
		{
			name: "开启 beforeDeploy 默认策略为 abort",
			yaml: `name: my-app
release:
  provider: github
  repository: acme/my-app
backup:
  beforeDeploy: true
`,
			wantBefore:    true,
			wantOnFailure: "abort",
		},
		{
			name: "开启 beforeDeploy 且 onFailure=WARN 忽略大小写",
			yaml: `name: my-app
release:
  provider: github
  repository: acme/my-app
backup:
  beforeDeploy: true
  onFailure: WARN
`,
			wantBefore:    true,
			wantOnFailure: "warn",
		},
		{
			name: "非法 onFailure 报错",
			yaml: `name: my-app
release:
  provider: github
  repository: acme/my-app
backup:
  beforeDeploy: true
  onFailure: ignore
`,
			wantErrContain: "backup.onFailure",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "deploy.yaml"), []byte(tt.yaml), 0o644); err != nil {
				t.Fatal(err)
			}
			cfg, err := ReadProjectConfig(dir)
			if tt.wantErrContain != "" {
				if err == nil || !filepathContains(err.Error(), tt.wantErrContain) {
					t.Fatalf("期望报错包含 %q，得到 %v", tt.wantErrContain, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("不应报错，得到 %v", err)
			}
			if cfg.ShouldBackupBeforeDeploy() != tt.wantBefore {
				t.Fatalf("ShouldBackupBeforeDeploy()=%v, want %v", cfg.ShouldBackupBeforeDeploy(), tt.wantBefore)
			}
			if cfg.BackupOnFailure() != tt.wantOnFailure {
				t.Fatalf("BackupOnFailure()=%q, want %q", cfg.BackupOnFailure(), tt.wantOnFailure)
			}
		})
	}
}

func TestReadProjectConfigReleaseFilter(t *testing.T) {
	t.Run("显式对象形态 filter{include, exclude} 与通配符/去重", func(t *testing.T) {
		dir := t.TempDir()
		raw := []byte(`name: portal
release:
  provider: github
  repository: acme/monorepo
  asset: "*-linux-amd64.zip"
  filter:
    include:
      - "web"
      - "admin-*"
      - "WEB"
    exclude:
      - "beta"
      - "*-debug*"
      - "BETA"
`)
		if err := os.WriteFile(filepath.Join(dir, "deploy.yaml"), raw, 0o644); err != nil {
			t.Fatal(err)
		}
		cfg, err := ReadProjectConfig(dir)
		if err != nil {
			t.Fatal(err)
		}
		if !cfg.Release.AssetExplicit() {
			t.Fatal("显式设置 asset 时 AssetExplicit() 应为 true")
		}
		f := cfg.Release.EffectiveFilter()
		if !f.IsActive() || len(f.Include) != 2 || len(f.Exclude) != 2 {
			t.Fatalf("期望去重后 2 个 include 与 2 个 exclude, 得到: %+v", f)
		}
		if !f.MatchAsset("WEB-linux-amd64.zip") {
			t.Fatal("WEB-linux-amd64.zip 应大小写不敏感匹配")
		}
		if !f.MatchAsset("Admin-Console-linux-amd64.zip") {
			t.Fatal("admin-* 应匹配 Admin-Console-linux-amd64.zip")
		}
		if f.MatchAsset("web-beta-linux-amd64.zip") {
			t.Fatal("含 beta 的资产应被 exclude 排除")
		}
		if f.MatchAsset("admin-debug-linux-amd64.zip") {
			t.Fatal("匹配 *-debug* 的资产应被 exclude 排除")
		}
		if f.MatchAsset("api-linux-amd64.zip") {
			t.Fatal("api 资产不应匹配 web / admin-*")
		}
	})

	t.Run("仅配置 include 且未显式设置 asset", func(t *testing.T) {
		dir := t.TempDir()
		raw := []byte(`name: portal
release:
  provider: github
  repository: acme/monorepo
  filter:
    include: ["web"]
`)
		if err := os.WriteFile(filepath.Join(dir, "deploy.yaml"), raw, 0o644); err != nil {
			t.Fatal(err)
		}
		cfg, err := ReadProjectConfig(dir)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Release.AssetExplicit() {
			t.Fatal("未显式设置 asset 时 AssetExplicit() 应为 false")
		}
		f := cfg.Release.EffectiveFilter()
		if !f.IsActive() || !f.MatchAsset("web-v1.0.zip") || f.MatchAsset("api-v1.0.zip") {
			t.Fatalf("仅 include 过滤异常: %+v", f)
		}
	})

	t.Run("拒绝各种非显式简写语法", func(t *testing.T) {
		cases := []struct {
			name string
			yaml string
		}{
			{
				name: "filter 直接写字符串",
				yaml: "name: portal\nrelease:\n  provider: github\n  repository: acme/monorepo\n  filter: \"web\"\n",
			},
			{
				name: "filter 直接写数组",
				yaml: "name: portal\nrelease:\n  provider: github\n  repository: acme/monorepo\n  filter: [\"web\", \"admin\"]\n",
			},
			{
				name: "include 直接写字符串而非数组",
				yaml: "name: portal\nrelease:\n  provider: github\n  repository: acme/monorepo\n  filter:\n    include: \"web\"\n",
			},
			{
				name: "exclude 直接写字符串而非数组",
				yaml: "name: portal\nrelease:\n  provider: github\n  repository: acme/monorepo\n  filter:\n    exclude: \"beta\"\n",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				dir := t.TempDir()
				if err := os.WriteFile(filepath.Join(dir, "deploy.yaml"), []byte(tc.yaml), 0o644); err != nil {
					t.Fatal(err)
				}
				if _, err := ReadProjectConfig(dir); err == nil {
					t.Fatalf("期望拒绝简写 %q，但解析成功", tc.name)
				}
			})
		}
	})

	t.Run("非法 glob 通配符报错", func(t *testing.T) {
		dir := t.TempDir()
		raw := []byte(`name: portal
release:
  provider: github
  repository: acme/monorepo
  filter:
    include: ["[unclosed"]
`)
		if err := os.WriteFile(filepath.Join(dir, "deploy.yaml"), raw, 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := ReadProjectConfig(dir)
		if err == nil || !filepathContains(err.Error(), "release.filter.include") {
			t.Fatalf("期望非法 glob 报错, 得到: %v", err)
		}
	})
}
