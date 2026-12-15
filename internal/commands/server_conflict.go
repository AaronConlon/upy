package commands

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/AaronConlon/upy/internal/config"
	"github.com/AaronConlon/upy/internal/i18n"
	"github.com/AaronConlon/upy/internal/log"
	"github.com/AaronConlon/upy/internal/server"
	"github.com/AaronConlon/upy/internal/ui"
	"golang.org/x/term"
)

// 供测试注入的钩子
var (
	isInteractiveTTY = func() bool {
		return term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stderr.Fd()))
	}
	selectConflictAction = ui.Select
	findActiveServerTask = server.FindActiveTask
	cancelServerTask     = server.CancelActiveTask
)

// resolveServerConflict 检查本机 upy server 是否正在执行同项目的 Webhook 部署任务。
// 返回 proceed=true 表示可以继续执行本次 CLI 部署；proceed=false 且 err==nil 表示用户主动选择退出。
func resolveServerConflict(projectName, root string) (proceed bool, err error) {
	if server.IsServerManagedProcess() {
		return true, nil
	}

	authToken := lookupLocalServerAuthToken(root)
	active, _ := findActiveServerTask(projectName, root, authToken)
	if active == nil {
		return true, nil
	}

	elapsed := ui.FormatDuration(time.Since(active.Task.StartedAt))
	target := active.Task.Target
	if target == "" {
		target = "latest"
	}

	// 已完成下载、进入正式部署阶段：禁止终止，也不允许执行本次 CLI 部署
	if active.Task.Phase != server.PhaseDownloading {
		log.Warn(fmt.Sprintf(i18n.T("检测到 upy server 正在正式部署项目 %s（任务 ID: %s，目标版本: %s，已运行: %s）"),
			active.Task.Project, active.Task.ID, target, elapsed))
		if active.LogURL != "" {
			log.Info(i18n.T("查看后台任务日志: ") + active.LogURL)
		}
		return false, fmt.Errorf(i18n.T("后台部署任务 %s 已完成下载并进入正式部署阶段，无法终止，请等待其完成后再试"), active.Task.ID)
	}

	// 正在下载 bundle 阶段：提示用户并允许在交互终端中二选一
	log.Warn(fmt.Sprintf(i18n.T("检测到 upy server 正在后台下载项目 %s 的 bundle（任务 ID: %s，目标版本: %s，已运行: %s）"),
		active.Task.Project, active.Task.ID, target, elapsed))
	if active.LogURL != "" {
		log.Info(i18n.T("查看后台任务日志: ") + active.LogURL)
	}

	if !isInteractiveTTY() {
		return false, fmt.Errorf(i18n.T("项目 %s 当前有正在下载中的后台部署任务 %s（非交互终端无法确认终止），请稍后再试"), active.Task.Project, active.Task.ID)
	}

	idx, selErr := selectConflictAction(i18n.T("请选择操作"), []ui.SelectOption{
		{
			Label: i18n.T("退出"),
			Hint:  i18n.T("保留后台 Webhook 部署任务继续执行"),
		},
		{
			Label: i18n.T("取消后台部署任务，立即执行本次部署"),
			Hint:  i18n.T("仅在下载阶段可终止；若后台刚好进入正式部署阶段将自动中止"),
		},
	})
	if selErr != nil || idx == 0 {
		log.Info(i18n.T("已退出，保留后台部署任务继续执行。"))
		return false, nil
	}

	log.Step(fmt.Sprintf(i18n.T("正在终止后台下载任务 %s..."), active.Task.ID))
	if err := cancelServerTask(active.BaseURL, active.Task.ID, authToken); err != nil {
		if errors.Is(err, server.ErrTaskNotCancellable) {
			return false, fmt.Errorf(i18n.T("后台部署任务 %s 刚刚已完成下载并进入正式部署阶段，无法终止，请等待其完成后再试"), active.Task.ID)
		}
		return false, err
	}

	log.Ok(fmt.Sprintf(i18n.T("已终止后台下载任务 %s，继续执行本次部署"), active.Task.ID))
	return true, nil
}

func lookupLocalServerAuthToken(root string) string {
	if userCfg, err := config.LoadUserConfig(); err == nil && userCfg != nil {
		if tok := strings.TrimSpace(userCfg.Server.Token); tok != "" {
			return tok
		}
	}
	if root != "" {
		if projCfg, err := config.ReadProjectConfig(root); err == nil && projCfg != nil {
			if sec := strings.TrimSpace(projCfg.InboundSecret()); sec != "" {
				return sec
			}
		}
	}
	return ""
}
