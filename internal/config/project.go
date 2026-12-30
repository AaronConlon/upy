// 服务器项目配置 (cwd 或 --root 目录下的 deploy.yaml)
// 字段: name / release{provider, repository, asset} / releases{keep}
package config

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/AaronConlon/upy/internal/i18n"
	"gopkg.in/yaml.v3"
)

// ReleaseFilter 资产文件名关键词过滤规则（仅支持显式对象形态 {include, exclude}）。
// 匹配不区分大小写，支持子串与 */?/[...] 通配符。
type ReleaseFilter struct {
	Include []string `yaml:"include,omitempty"`
	Exclude []string `yaml:"exclude,omitempty"`
}

// IsActive 返回是否配置了任意包含或排除过滤规则
func (rf *ReleaseFilter) IsActive() bool {
	return rf != nil && (len(rf.Include) > 0 || len(rf.Exclude) > 0)
}

// MatchAsset 判断资产文件名是否满足过滤规则（不区分大小写，含 *?[] 时按 Glob 匹配，否则按子串匹配）
func (rf *ReleaseFilter) MatchAsset(assetName string) bool {
	if !rf.IsActive() {
		return true
	}
	if len(rf.Include) > 0 {
		matched := false
		for _, p := range rf.Include {
			if matchAssetPattern(assetName, p) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	for _, p := range rf.Exclude {
		if matchAssetPattern(assetName, p) {
			return false
		}
	}
	return true
}

func matchAssetPattern(assetName, pattern string) bool {
	name := strings.ToLower(strings.TrimSpace(assetName))
	pat := strings.ToLower(strings.TrimSpace(pattern))
	if pat == "" {
		return true
	}
	if strings.ContainsAny(pat, "*?[") {
		ok, err := path.Match(pat, name)
		return err == nil && ok
	}
	return strings.Contains(name, pat)
}

func validateFilterPatterns(field string, patterns []string) error {
	for _, p := range patterns {
		if strings.ContainsAny(p, "*?[") {
			if _, err := path.Match(strings.ToLower(p), ""); err != nil {
				return fmt.Errorf(i18n.T("deploy.yaml 无效: %s 包含非法通配符 %q (%v)"), field, p, err)
			}
		}
	}
	return nil
}

// ProjectRelease 描述 bundle 来源
type ProjectRelease struct {
	Provider      string         `yaml:"provider"`
	Repository    string         `yaml:"repository"` // owner/repo
	Asset         string         `yaml:"asset"`      // 默认 bundle.zip
	Filter        *ReleaseFilter `yaml:"filter,omitempty"`
	assetExplicit bool
}

// AssetExplicit 返回用户是否在 deploy.yaml 中显式配置了 release.asset
func (r *ProjectRelease) AssetExplicit() bool {
	return r != nil && r.assetExplicit
}

// EffectiveFilter 返回归一化与去重后的生效过滤规则
func (r *ProjectRelease) EffectiveFilter() *ReleaseFilter {
	if r == nil || r.Filter == nil {
		return nil
	}
	inc := dedupStrings(r.Filter.Include)
	exc := dedupStrings(r.Filter.Exclude)
	if len(inc) == 0 && len(exc) == 0 {
		return nil
	}
	return &ReleaseFilter{
		Include: inc,
		Exclude: exc,
	}
}

func dedupStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			continue
		}
		key := strings.ToLower(trimmed)
		if !seen[key] {
			seen[key] = true
			out = append(out, trimmed)
		}
	}
	return out
}

// ProjectReleases 保留策略 (清理逻辑目前只保留当前版本, keep 仅作配置兼容)
type ProjectReleases struct {
	Keep int `yaml:"keep"`
}

// ProjectBundles 压缩包保留策略 (默认保留最多 3 个，支持 0~100)
type ProjectBundles struct {
	Keep *int `yaml:"keep"`
}

// UnmarshalYAML 支持 bundles: 3 直接写数字，或 bundles: { keep: 3 }
func (pb *ProjectBundles) UnmarshalYAML(value *yaml.Node) error {
	var intVal int
	if err := value.Decode(&intVal); err == nil {
		pb.Keep = &intVal
		return nil
	}
	type rawProjectBundles ProjectBundles
	var raw rawProjectBundles
	if err := value.Decode(&raw); err != nil {
		return err
	}
	pb.Keep = raw.Keep
	return nil
}

// ProjectService 服务器端系统服务配置
type ProjectService struct {
	User  string `yaml:"user"`
	Group string `yaml:"group"`
	Unit  string `yaml:"unit"`
}

// ProjectBackup 服务器端备份配置 (可选)
type ProjectBackup struct {
	Script       string `yaml:"script"`                 // 自定义脚本路径 (相对项目根目录，缺省自动探测)
	Dir          string `yaml:"dir"`                    // 备份产物归档目录 (相对项目根目录，默认 backups)
	Retention    int    `yaml:"retention"`              // 自动轮转保留的最大备份份数 (0 表示不自动清理)
	Timeout      string `yaml:"timeout"`                // 备份超时时间 (默认 15m)
	BeforeDeploy bool   `yaml:"beforeDeploy,omitempty"` // 是否在正式部署激活前自动执行一次备份
	OnFailure    string `yaml:"onFailure,omitempty"`    // 部署前备份失败策略: abort (默认) | warn
}

// ProjectInboundWebhook 项目部署 Webhook 接收端配置
type ProjectInboundWebhook struct {
	Secret string `yaml:"secret,omitempty"` // 用于 HMAC-SHA256 签名校验或项目专属 Token
}

// ProjectCrypto 服务器端 bundle 加密/解密配置 (可选)
type ProjectCrypto struct {
	Password string `yaml:"password,omitempty"` // 用于解密加密 bundle (纯 Go 原生解密)
}

// ProjectConfig 服务器端项目配置
type ProjectConfig struct {
	Name     string                 `yaml:"name"`
	Release  *ProjectRelease        `yaml:"release"`
	Releases ProjectReleases        `yaml:"releases"`
	Bundles  *ProjectBundles        `yaml:"bundles"` // 可选: bundle 压缩包保留策略 (默认最多保留 3 个，范围 0~100)
	Bundle   *ProjectBundles        `yaml:"bundle"`  // 兼容单数别名 bundle
	Service  *ProjectService        `yaml:"service"` // 可选: 允许在服务器端显式配置运行账号与 unit
	Backup   *ProjectBackup         `yaml:"backup"`  // 可选: 备份脚本与轮转配置
	Notify   *ProjectNotify         `yaml:"notify"`  // 可选: 项目级部署/备份通知配置
	Webhook  *ProjectInboundWebhook `yaml:"webhook,omitempty"`
	Crypto   *ProjectCrypto         `yaml:"crypto,omitempty"` // 可选: bundle 解密配置
}

// CryptoPassword 返回当前项目配置的解密密码
func (c *ProjectConfig) CryptoPassword() string {
	if c == nil || c.Crypto == nil {
		return ""
	}
	return strings.TrimSpace(c.Crypto.Password)
}

// InboundSecret 返回当前项目的入站 Webhook 密钥
func (c *ProjectConfig) InboundSecret() string {
	if c == nil || c.Webhook == nil {
		return ""
	}
	return strings.TrimSpace(c.Webhook.Secret)
}

// ActiveBarks 返回当前项目生效的 Bark 渠道
func (c *ProjectConfig) ActiveBarks() []UserBark {
	if c == nil {
		return nil
	}
	return c.Notify.ActiveBarks()
}

// ActiveWebhooks 返回当前项目生效的 Webhook 渠道
func (c *ProjectConfig) ActiveWebhooks() []ProjectWebhook {
	if c == nil {
		return nil
	}
	return c.Notify.ActiveWebhooks()
}

// BundlesKeep 返回当前项目生效的 bundle 压缩包保留数量 (默认 3, 范围 0~100)
func (c *ProjectConfig) BundlesKeep() int {
	if c == nil {
		return 3
	}
	b := c.Bundles
	if b == nil {
		b = c.Bundle
	}
	if b == nil || b.Keep == nil {
		return 3
	}
	return *b.Keep
}

// ShouldBackupBeforeDeploy 返回是否配置了部署前自动备份
func (c *ProjectConfig) ShouldBackupBeforeDeploy() bool {
	return c != nil && c.Backup != nil && c.Backup.BeforeDeploy
}

// BackupOnFailure 返回部署前自动备份失败的处理策略: "abort" (默认) 或 "warn"
func (c *ProjectConfig) BackupOnFailure() string {
	if c != nil && c.Backup != nil && strings.EqualFold(strings.TrimSpace(c.Backup.OnFailure), "warn") {
		return "warn"
	}
	return "abort"
}

// ReadProjectConfig 读取并校验服务器端 deploy.yaml
func ReadProjectConfig(root string) (*ProjectConfig, error) {
	path := filepath.Join(root, "deploy.yaml")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf(i18n.T("在 %s 中找不到 deploy.yaml（请在项目目录中运行 upy，或用 --root 指定目录）"), root)
	}
	var cfg ProjectConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf(i18n.T("deploy.yaml 无效: %v"), err)
	}
	if strings.TrimSpace(cfg.Name) == "" {
		return nil, i18n.Error("deploy.yaml 无效: name 为必填且不能为空")
	}
	if cfg.Release == nil {
		return nil, i18n.Error("deploy.yaml 无效: 缺少 release 配置块 (provider, repository, asset)")
	}
	if cfg.Release.Provider != "github" {
		return nil, fmt.Errorf(i18n.T("deploy.yaml 无效: release.provider 仅支持 'github'，当前为 '%s'"), cfg.Release.Provider)
	}
	parts := strings.Split(cfg.Release.Repository, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return nil, i18n.Error("deploy.yaml 无效: release.repository 格式应为 'owner/repo'")
	}
	if strings.TrimSpace(cfg.Release.Asset) == "" {
		cfg.Release.Asset = "bundle.zip"
		cfg.Release.assetExplicit = false
	} else {
		cfg.Release.Asset = strings.TrimSpace(cfg.Release.Asset)
		cfg.Release.assetExplicit = true
	}
	if eff := cfg.Release.EffectiveFilter(); eff != nil {
		if err := validateFilterPatterns("release.filter.include", eff.Include); err != nil {
			return nil, err
		}
		if err := validateFilterPatterns("release.filter.exclude", eff.Exclude); err != nil {
			return nil, err
		}
		cfg.Release.Filter = eff
	}
	if cfg.Releases.Keep <= 0 {
		cfg.Releases.Keep = 1
	}

	// 校验并设置 bundles 保留策略 (默认保留最多 3 个，支持 0~100)
	bundlesCfg := cfg.Bundles
	if bundlesCfg == nil {
		bundlesCfg = cfg.Bundle
	}
	keep := 3
	if bundlesCfg != nil && bundlesCfg.Keep != nil {
		keep = *bundlesCfg.Keep
		if keep < 0 || keep > 100 {
			return nil, fmt.Errorf(i18n.T("deploy.yaml 无效: bundles.keep 必须在 0 到 100 之间 (当前为 %d)"), keep)
		}
	}
	cfg.Bundles = &ProjectBundles{Keep: &keep}

	if cfg.Backup != nil {
		if onFail := strings.ToLower(strings.TrimSpace(cfg.Backup.OnFailure)); onFail != "" {
			if onFail != "abort" && onFail != "warn" {
				return nil, fmt.Errorf(i18n.T("deploy.yaml 无效: backup.onFailure 仅支持 'abort' 或 'warn' (当前为 '%s')"), cfg.Backup.OnFailure)
			}
			cfg.Backup.OnFailure = onFail
		}
	}

	return &cfg, nil
}
