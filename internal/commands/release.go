// upy release [list|latest|<版本>] [--force] [--root <dir>]
package commands

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/AaronConlon/upy/internal/bundle"
	"github.com/AaronConlon/upy/internal/config"
	"github.com/AaronConlon/upy/internal/deploy"
	"github.com/AaronConlon/upy/internal/github"
	"github.com/AaronConlon/upy/internal/i18n"
	"github.com/AaronConlon/upy/internal/log"
	"github.com/AaronConlon/upy/internal/projectlock"
	"github.com/AaronConlon/upy/internal/server"
	"github.com/AaronConlon/upy/internal/state"
	"github.com/AaronConlon/upy/internal/ui"
)

// ReleaseArgs release 命令参数
type ReleaseArgs struct {
	Target    string
	Force     bool
	Verbose   bool
	Root      string
	StartedAt time.Time
}

// Release 执行 release 命令
func Release(args ReleaseArgs) error {
	startedAt := args.StartedAt
	if startedAt.IsZero() {
		startedAt = time.Now()
	}
	ui.PrintProjectBanner(args.Root, ui.BannerOptions{})

	cfg, err := config.ReadProjectConfig(args.Root)
	if err != nil {
		return err
	}

	if args.Target == "list" {
		return listReleaseHistory(cfg)
	}

	proceed, err := resolveServerConflict(cfg.Name, args.Root)
	if err != nil {
		return err
	}
	if !proceed {
		return nil
	}

	var release *github.GHRelease
	var asset *github.GHAsset
	switch {
	case args.Target == "":
		log.Step(i18n.T("正在列出 ") + log.Sky(cfg.Release.Repository) + i18n.T(" 的版本..."))
		rels, err := github.ListReleases(cfg.Release.Repository)
		if err != nil {
			return err
		}
		if len(rels) == 0 {
			return fmt.Errorf(i18n.T("仓库 %s 没有任何已发布版本。"), cfg.Release.Repository)
		}

		matched := filterReleasesForProject(rels, cfg)
		if len(matched) == 0 {
			return fmt.Errorf(i18n.T("仓库 %s 的 %d 个版本中均未找到符合条件的资产（请检查 deploy.yaml 中的 release.asset / release.filter 配置）。"), cfg.Release.Repository, len(rels))
		}
		if hidden := len(rels) - len(matched); hidden > 0 {
			log.Info(fmt.Sprintf(i18n.T("已按资产规则过滤掉 %d 个无关版本，当前可选 %d 个版本"), hidden, len(matched)))
		}

		st, _ := state.Read(args.Root)
		bundlesDir := filepath.Join(args.Root, "bundles")

		opts := make([]ui.SelectOption, len(matched))
		for i, item := range matched {
			r := item.Release
			a := item.Asset
			badge := ""
			warn := ""
			hint := r.Name

			if st != nil && st.CurrentVersion != "" && st.CurrentVersion == r.Tag {
				badge = i18n.T("(当前正在运行 / ACTIVE)")
			} else if st != nil && st.PreviousVersion != "" && st.PreviousVersion == r.Tag {
				badge = i18n.T("(上一稳定版本 / ROLLBACK)")
			}

			cacheName := a.Name
			if !assetNameHasTag(a.Name, r.Tag) {
				cacheName = r.Tag + "-" + a.Name
			}
			localZip := filepath.Join(bundlesDir, cacheName)
			if fi, err := os.Stat(localZip); err == nil && fi.Size() > 0 {
				pkgVer := bundle.ReadPackageJSONVersionFromZip(localZip)
				if pkgVer != "" {
					normTag := strings.TrimPrefix(r.Tag, "v")
					normPkg := strings.TrimPrefix(pkgVer, "v")
					if normTag != normPkg {
						warn = fmt.Sprintf("⚠️ (package: %s)", pkgVer)
					}
				}
				hint = fmt.Sprintf(i18n.T("[已缓存 %s] %s"), humanSize(fi.Size()), r.Name)
			} else {
				hint = fmt.Sprintf("%s（%s）", a.Name, humanSize(a.Size))
				if r.Name != "" && r.Name != r.Tag {
					hint += " · " + r.Name
				}
			}

			opts[i] = ui.SelectOption{
				Label: r.Tag,
				Hint:  strings.TrimSpace(hint),
				Badge: badge,
				Warn:  warn,
			}
		}
		idx, err := ui.Select(i18n.T("请选择要部署的版本"), opts)
		if err != nil {
			return err
		}
		release = &matched[idx].Release
		asset = matched[idx].Asset
	case args.Target == "latest":
		log.Step(i18n.T("正在获取 ") + log.Sky(cfg.Release.Repository) + i18n.T(" 的最新版本..."))
		release, asset, err = resolveLatestRelease(cfg, github.GetLatest, github.ListReleases)
		if err != nil {
			return err
		}
	default:
		log.Step(i18n.T("正在获取 ") + log.Sky(cfg.Release.Repository) + i18n.T(" 的 ") + log.Sky(args.Target) + i18n.T(" 版本..."))
		release, err = github.GetByTag(cfg.Release.Repository, args.Target)
		if err != nil {
			return err
		}
	}
	log.Ok(i18n.T("已选择版本 ") + log.Green(release.Tag))

	if asset == nil {
		asset, err = matchProjectAsset(release, cfg)
		if err != nil {
			return err
		}
	}

	// 在读写 bundles/ 缓存和下载资产前先获取项目排他锁，防止与并发进程互相删除或重复下载；
	// 后续 DeployBundle 在同进程内可重入该锁并将动作升级为“部署”。
	dlLock, err := projectlock.Acquire(args.Root, i18n.T("下载中"))
	if err != nil {
		return err
	}
	defer dlLock.Release()

	// bundle 缓存保留到 <root>/bundles/:
	// - 资产名本身含版本号 (如 test-deploy-website-v0.5.2-20260815.zip) → 沿用资产原始名
	// - 资产名固定不含版本 (如 bundle.zip) → 加上 <tag>- 前缀, 避免不同版本互相覆盖复用
	bundlesDir := filepath.Join(args.Root, "bundles")
	os.MkdirAll(bundlesDir, 0o755)
	_ = os.Chmod(bundlesDir, 0o755)
	cacheName := asset.Name
	if !assetNameHasTag(asset.Name, release.Tag) {
		cacheName = release.Tag + "-" + asset.Name
	}
	localZip := filepath.Join(bundlesDir, cacheName)

	zipPath := localZip
	reuseCache := checkBundleCache(localZip, release.Tag, args.Force)

	if !reuseCache {
		_ = os.Remove(localZip)
		log.Step(i18n.T("⬇️  正在下载资产 ") + asset.Name + "（" + humanSize(asset.Size) + "）...")
		dlStartedAt := time.Now()
		if err := github.DownloadAsset(cfg.Release.Repository, asset, localZip); err != nil {
			_ = os.Remove(localZip)
			return err
		}
		if v := bundle.ManifestVersionFromZip(localZip); v == "" {
			_ = os.Remove(localZip)
			return i18n.Error("下载完成但 bundle 格式无效或缺少 upy.yaml 清单文件，已清理损坏文件")
		}
		dlElapsed := ui.FormatDuration(time.Since(dlStartedAt))
		log.Ok(fmt.Sprintf(i18n.T("已保存到 %s（耗时 %s）"), log.Path(localZip), dlElapsed))
	}

	// 若当前为 upy server 托管的后台任务，下载完成后原子切换为 deploying 阶段；
	// 若在此临界点已被本地 CLI 取消，则立即中止，绝不进入 DeployBundle。
	if err := server.ReportPhaseDeploying(); err != nil {
		return err
	}

	log.Info(fmt.Sprintf(i18n.T("开始部署 %s v%s%s"), cfg.Name, stripV(release.Tag), forceSuffix(args.Force)))
	_, err = deploy.DeployBundle(zipPath, deploy.Options{
		Force:     args.Force,
		Verbose:   args.Verbose,
		Root:      args.Root,
		StartedAt: startedAt,
	})
	if err != nil {
		return err
	}
	// 只在 release 完整成功后登记；下载、解压或部署失败时不会污染本地项目列表。
	if err := config.SaveLocalProject(cfg.Name, args.Root); err != nil {
		log.Warn(i18n.T("部署成功，但无法记录本地项目: ") + err.Error())
	}
	return nil
}

type matchedRelease struct {
	Release github.GHRelease
	Asset   *github.GHAsset
}

func repoShortName(repository string) string {
	if parts := strings.Split(repository, "/"); len(parts) == 2 {
		return parts[1]
	}
	return ""
}

// matchProjectAsset 先按 release.filter 过滤资产文件名，再按 release.asset 定位目标资产。
// 若未显式配置 release.asset 且配置了 release.filter 包含规则，则在过滤后的资产中自动挑选 .zip / .zip.enc 压缩包。
func matchProjectAsset(release *github.GHRelease, cfg *config.ProjectConfig) (*github.GHAsset, error) {
	if release == nil {
		return nil, i18n.Error("Release 信息为空")
	}
	filter := cfg.Release.EffectiveFilter()
	candidate := *release
	if filter.IsActive() {
		eligible := make([]github.GHAsset, 0, len(release.Assets))
		for _, a := range release.Assets {
			if filter.MatchAsset(a.Name) {
				eligible = append(eligible, a)
			}
		}
		if len(eligible) == 0 {
			return nil, fmt.Errorf(i18n.T("版本 %s 中没有符合资产过滤条件的资产。"), release.Tag)
		}
		candidate.Assets = eligible
	}

	asset, err := github.FindAsset(&candidate, cfg.Release.Asset, cfg.Name, repoShortName(cfg.Release.Repository))
	if err == nil {
		return asset, nil
	}
	if !cfg.Release.AssetExplicit() && filter != nil && len(filter.Include) > 0 {
		if picked := pickFilteredArchiveAsset(&candidate); picked != nil {
			return picked, nil
		}
	}
	return nil, err
}

func pickFilteredArchiveAsset(release *github.GHRelease) *github.GHAsset {
	var archives []*github.GHAsset
	for i := range release.Assets {
		a := &release.Assets[i]
		lower := strings.ToLower(a.Name)
		if strings.HasSuffix(lower, ".zip") || strings.HasSuffix(lower, ".zip.enc") {
			archives = append(archives, a)
		}
	}
	if len(archives) == 0 {
		return nil
	}
	if len(archives) == 1 {
		return archives[0]
	}
	tagLower := strings.ToLower(release.Tag)
	normTag := strings.TrimPrefix(tagLower, "v")
	for _, a := range archives {
		if strings.Contains(strings.ToLower(a.Name), tagLower) {
			return a
		}
	}
	if normTag != "" {
		for _, a := range archives {
			if strings.Contains(strings.ToLower(a.Name), normTag) {
				return a
			}
		}
	}
	return archives[0]
}

// filterReleasesForProject 按资产过滤与匹配规则筛选可用版本，保留原始发布倒序。
func filterReleasesForProject(rels []github.GHRelease, cfg *config.ProjectConfig) []matchedRelease {
	out := make([]matchedRelease, 0, len(rels))
	for _, r := range rels {
		a, err := matchProjectAsset(&r, cfg)
		if err != nil {
			continue
		}
		out = append(out, matchedRelease{Release: r, Asset: a})
	}
	return out
}

// resolveLatestRelease 解析最新正式版本：
// - 配置了 release.filter 时，从发布列表中筛选最新的非预发布匹配版本；
// - 未配置过滤时优先走 GetLatest 快速路径，若最新 Release 不包含匹配资产则自动回退检索最近的匹配正式版本。
func resolveLatestRelease(
	cfg *config.ProjectConfig,
	getLatest func(repo string) (*github.GHRelease, error),
	listReleases func(repo string) ([]github.GHRelease, error),
) (*github.GHRelease, *github.GHAsset, error) {
	filter := cfg.Release.EffectiveFilter()
	if !filter.IsActive() {
		rel, err := getLatest(cfg.Release.Repository)
		if err != nil {
			return nil, nil, err
		}
		asset, matchErr := matchProjectAsset(rel, cfg)
		if matchErr == nil {
			return rel, asset, nil
		}
		// 仓库最新的 Release 不包含本项目资产（多资源仓库），尝试从历史列表中找最近的匹配正式版本
		rels, listErr := listReleases(cfg.Release.Repository)
		if listErr != nil {
			return nil, nil, matchErr
		}
		for _, item := range filterReleasesForProject(rels, cfg) {
			if !item.Release.Prerelease {
				log.Info(fmt.Sprintf(i18n.T("最新 Release %s 不包含匹配资产，已自动定位至最近的匹配版本 %s"), rel.Tag, item.Release.Tag))
				picked := item.Release
				return &picked, item.Asset, nil
			}
		}
		return nil, nil, matchErr
	}

	rels, err := listReleases(cfg.Release.Repository)
	if err != nil {
		return nil, nil, err
	}
	matched := filterReleasesForProject(rels, cfg)
	prereleaseCount := 0
	for _, item := range matched {
		if item.Release.Prerelease {
			prereleaseCount++
			continue
		}
		picked := item.Release
		return &picked, item.Asset, nil
	}
	if prereleaseCount > 0 {
		return nil, nil, fmt.Errorf(i18n.T("仓库 %s 没有符合过滤条件的正式版本（存在 %d 个匹配的预发布版本，请运行 upy release 交互选择或指定版本号）。"), cfg.Release.Repository, prereleaseCount)
	}
	return nil, nil, fmt.Errorf(i18n.T("仓库 %s 中没有符合资产过滤条件的正式版本（请检查 deploy.yaml 中的 release.asset / release.filter 配置）。"), cfg.Release.Repository)
}

func listReleaseHistory(cfg *config.ProjectConfig) error {
	repo := cfg.Release.Repository
	log.Step(i18n.T("正在列出 ") + log.Sky(repo) + i18n.T(" 的版本..."))
	rels, err := github.ListReleases(repo)
	if err != nil {
		return err
	}
	if len(rels) == 0 {
		log.Info(i18n.T("仓库 ") + repo + i18n.T(" 没有任何已发布版本。"))
		return nil
	}
	matched := filterReleasesForProject(rels, cfg)
	if len(matched) == 0 {
		log.Info(fmt.Sprintf(i18n.T("仓库 %s 的 %d 个版本中均未找到符合条件的资产（请检查 deploy.yaml 中的 release.asset / release.filter 配置）。"), repo, len(rels)))
		return nil
	}
	fmt.Println(i18n.T("\n发布历史:"))
	for i, item := range matched {
		r := item.Release
		a := item.Asset
		assets := a.Name + "（" + humanSize(a.Size) + "）"
		flags := ""
		if i == 0 {
			flags = i18n.T("  [最新]")
		}
		if r.Prerelease {
			flags += i18n.T("  [预发布]")
		}
		fmt.Printf("  %s%s\n", r.Tag, flags)
		fmt.Printf("    %s — %s\n", r.Name, assets)
	}
	if hidden := len(rels) - len(matched); hidden > 0 {
		log.Info(fmt.Sprintf(i18n.T("已按资产规则过滤掉 %d 个无关版本，当前显示 %d 个版本"), hidden, len(matched)))
	}
	return nil
}

func joinStr(parts []string, sep string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += sep
		}
		out += p
	}
	return out
}

// assetNameHasTag 判断资产文件名是否已包含版本语义 (大小写不敏感, 兼容带/不带 v 前缀)
func assetNameHasTag(assetName, tag string) bool {
	n := strings.ToLower(assetName)
	if strings.Contains(n, strings.ToLower(tag)) {
		return true
	}
	return strings.Contains(n, strings.TrimPrefix(strings.ToLower(tag), "v"))
}

// sameVersion 比较 manifest 版本与 release tag 是否一致 (大小写与 v 前缀不敏感)
func sameVersion(manifestVersion, tag string) bool {
	mv := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(manifestVersion)), "v")
	tv := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(tag)), "v")
	return mv == tv
}

// checkBundleCache 检查本地 bundle 缓存是否可直接复用；若损坏或版本不一致则清理
func checkBundleCache(localZip, targetTag string, force bool) bool {
	if _, err := os.Stat(localZip); err != nil {
		return false
	}
	if force {
		log.Info(i18n.T("♻️  --force 已指定，重新下载覆盖本地 bundle"))
		return false
	}
	// 复用前校验: zip 必须有效且 manifest 的 version 必须与目标版本一致, 否则清理并重新下载
	v := bundle.ManifestVersionFromZip(localZip)
	if v == "" {
		log.Warn(i18n.T("⚠️  本地缓存 bundle 损坏或无效，清理后重新下载"))
		_ = os.Remove(localZip)
		return false
	}
	if !sameVersion(v, targetTag) {
		log.Info(fmt.Sprintf(i18n.T("⚠️  本地缓存 bundle 的版本是 %s，与目标版本 %s 不一致，重新下载"), v, targetTag))
		_ = os.Remove(localZip)
		return false
	}
	log.Info(i18n.T("📦 本地已存在 bundle，直接复用 ") + log.Path(localZip) + i18n.T("（--force 可强制重新下载）"))
	return true
}
