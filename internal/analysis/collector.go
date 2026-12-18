package analysis

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/AaronConlon/upy/internal/config"
	"github.com/AaronConlon/upy/internal/state"
	"gopkg.in/yaml.v3"
)

// CollectAll 收集所有纳管项目的信息（只读加载配置，不自动删改 config.yaml；包含可选的当前目录或指定目录下的项目）
func CollectAll(candidateRoot string) ([]ProjectAnalysis, error) {
	cfg, err := config.LoadUserConfig()
	if err != nil {
		return nil, err
	}

	seenRoots := make(map[string]bool, len(cfg.Projects)+1)
	var list []ProjectAnalysis

	addProject := func(name, root string) {
		root = strings.TrimSpace(root)
		if root == "" {
			return
		}
		absRoot, err := filepath.Abs(root)
		if err != nil {
			absRoot = filepath.Clean(root)
		}
		if seenRoots[absRoot] {
			return
		}
		seenRoots[absRoot] = true

		if detected := detectProjectName(absRoot); detected != "" {
			name = detected
		} else {
			name = strings.TrimSpace(name)
		}
		if name == "" {
			name = filepath.Base(absRoot)
		}

		list = append(list, CollectProject(name, absRoot))
	}

	for _, lp := range cfg.Projects {
		addProject(lp.Name, lp.Root)
	}

	// 如果 candidateRoot 是有效的项目目录且未在登记列表中，自动加入分析范围；
	// 若其本身不是项目目录，则探测一层直接子目录中的 upy 项目。
	if candidateRoot = strings.TrimSpace(candidateRoot); candidateRoot != "" {
		absCandidate, err := filepath.Abs(candidateRoot)
		if err == nil {
			if isProjectDir(absCandidate) {
				addProject("", absCandidate)
			} else if entries, err := os.ReadDir(absCandidate); err == nil {
				for _, entry := range entries {
					if !entry.IsDir() {
						continue
					}
					subDir := filepath.Join(absCandidate, entry.Name())
					if isStrictProjectDir(subDir) {
						addProject("", subDir)
					}
				}
			}
		}
	}

	return list, nil
}

// CollectProject 深度收集单个项目的元数据与磁盘占用
func CollectProject(name, root string) ProjectAnalysis {
	pa := ProjectAnalysis{
		Name: name,
		Root: root,
		Type: "-",
	}

	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		pa.IsMissingRoot = true
		pa.Status = "missing"
		return pa
	}

	// 1. 读取 state.json
	st, err := state.Read(root)
	if err == nil && st != nil {
		pa.CurrentVersion = st.CurrentVersion
		pa.PreviousVersion = st.PreviousVersion
		pa.DeployedAtRaw = st.DeployedAt
		pa.UnitName = st.UnitName
		pa.Status = st.Status
		if st.Type != "" {
			pa.Type = normalizeType(st.Type)
		}
		if st.DeployedAt != "" {
			if t, err := time.Parse(time.RFC3339, st.DeployedAt); err == nil {
				pa.DeployedAt = &t
			} else if t, err := time.Parse(time.RFC3339Nano, st.DeployedAt); err == nil {
				pa.DeployedAt = &t
			}
		}
	}

	// 2. 解析当前活跃版本 (若 state 未记录则尝试解析 current 软链)
	if pa.CurrentVersion == "" {
		if link, err := os.Readlink(filepath.Join(root, "current")); err == nil {
			pa.CurrentVersion = filepath.Base(link)
		}
	}

	// 3. 探测部署类型 (如果 state 中未记录)
	if pa.Type == "-" || pa.Type == "" {
		if pa.CurrentVersion != "" {
			pa.Type = detectTypeFromDir(filepath.Join(root, "releases", pa.CurrentVersion))
		}
		if pa.Type == "-" || pa.Type == "" {
			pa.Type = detectTypeFromDir(root)
		}
		if pa.Type == "" {
			pa.Type = "-"
		}
	}

	// 4. 纠正运行状态
	if pa.Status == "" {
		if pa.CurrentVersion != "" {
			pa.Status = "active"
		} else {
			pa.Status = "undeployed"
		}
	}

	// 5. 递归测算各子模块空间占用（严格不穿透软链接）
	measureProjectDisk(&pa)

	return pa
}

// measureProjectDisk 递归测算项目空间，按 releases/bundles/backups/shared/other 细分
func measureProjectDisk(pa *ProjectAnalysis) {
	entries, err := os.ReadDir(pa.Root)
	if err != nil {
		return
	}

	for _, entry := range entries {
		entryName := entry.Name()
		entryPath := filepath.Join(pa.Root, entryName)

		switch entryName {
		case "releases":
			measureReleases(entryPath, pa)
		case "bundles":
			pa.BundlesBytes = calculateSize(entryPath)
		case "backups":
			pa.BackupsBytes = calculateSize(entryPath)
		case "shared":
			pa.SharedBytes = calculateSize(entryPath)
		default:
			// 其它文件、目录或根级软链 (如 current -> releases/vX.Y.Z)
			pa.OtherBytes += calculateSize(entryPath)
		}
	}

	pa.TotalBytes = pa.ReleasesBytes + pa.BundlesBytes + pa.BackupsBytes + pa.SharedBytes + pa.OtherBytes
}

// measureReleases 细分 releases 目录：区分当前活跃版本与历史旧版本
func measureReleases(releasesDir string, pa *ProjectAnalysis) {
	subEntries, err := os.ReadDir(releasesDir)
	if err != nil {
		return
	}

	for _, sub := range subEntries {
		subPath := filepath.Join(releasesDir, sub.Name())
		subSize := calculateSize(subPath)

		if sub.Name() == pa.CurrentVersion && pa.CurrentVersion != "" {
			pa.ActiveBytes += subSize
		} else {
			pa.OldReleaseBytes += subSize
		}
	}

	pa.ReleasesBytes = pa.ActiveBytes + pa.OldReleaseBytes
}

// calculateSize 递归计算目录或文件字节大小。严禁递归穿透软链接，杜绝重复计算。
func calculateSize(path string) int64 {
	var total int64
	_ = filepath.WalkDir(path, func(_ string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		// 遇到符号链接：仅记录该符号链接节点本身大小（~数十字节），不递归深入目标文件/目录
		if d.Type()&os.ModeSymlink != 0 {
			total += info.Size()
			return nil
		}
		if !d.IsDir() {
			total += info.Size()
		}
		return nil
	})
	return total
}

func isProjectDir(dir string) bool {
	if info, err := os.Stat(filepath.Join(dir, "deploy.yaml")); err == nil && !info.IsDir() {
		return true
	}
	if info, err := os.Stat(filepath.Join(dir, "state.json")); err == nil && !info.IsDir() {
		return true
	}
	return false
}

// isStrictProjectDir 用于父目录一层扫描，避免误把普通源码仓库里的 deploy.yaml 当作 upy 部署目录
func isStrictProjectDir(dir string) bool {
	if st, err := state.Read(dir); err == nil && st != nil && (st.CurrentVersion != "" || st.DeployedAt != "" || st.Type != "") {
		return true
	}
	if _, err := config.ReadProjectConfig(dir); err == nil {
		return true
	}
	return false
}

func detectProjectName(dir string) string {
	data, err := os.ReadFile(filepath.Join(dir, "deploy.yaml"))
	if err != nil {
		return ""
	}
	var probe struct {
		Name string `yaml:"name"`
	}
	if err := yaml.Unmarshal(data, &probe); err == nil {
		return strings.TrimSpace(probe.Name)
	}
	return ""
}

func detectTypeFromDir(dir string) string {
	data, err := os.ReadFile(filepath.Join(dir, "deploy.yaml"))
	if err != nil {
		return ""
	}
	var probe struct {
		Type    string `yaml:"type"`
		Service any    `yaml:"service"`
		System  any    `yaml:"system"`
		Docker  any    `yaml:"docker"`
		Static  any    `yaml:"static"`
	}
	if err := yaml.Unmarshal(data, &probe); err != nil {
		return ""
	}
	if probe.Type != "" {
		return normalizeType(probe.Type)
	}
	if probe.Service != nil || probe.System != nil {
		return "system"
	}
	if probe.Docker != nil {
		return "docker"
	}
	if probe.Static != nil {
		return "static"
	}
	return ""
}

func normalizeType(t string) string {
	t = strings.ToLower(strings.TrimSpace(t))
	switch t {
	case "system", "service":
		return "system"
	case "docker", "compose":
		return "docker"
	case "static", "spa":
		return "static"
	default:
		return t
	}
}
