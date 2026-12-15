package commands

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/AaronConlon/upy/internal/server"
	"github.com/AaronConlon/upy/internal/ui"
)

func saveConflictHooks(t *testing.T) {
	t.Helper()
	origTTY := isInteractiveTTY
	origSelect := selectConflictAction
	origFind := findActiveServerTask
	origCancel := cancelServerTask
	t.Cleanup(func() {
		isInteractiveTTY = origTTY
		selectConflictAction = origSelect
		findActiveServerTask = origFind
		cancelServerTask = origCancel
	})
}

func TestResolveServerConflict_ServerManagedSkips(t *testing.T) {
	saveConflictHooks(t)
	t.Setenv(server.EnvServerTaskID, "task-self-123")

	called := false
	findActiveServerTask = func(projectName, root, authToken string) (*server.ActiveTaskInfo, error) {
		called = true
		return nil, nil
	}

	proceed, err := resolveServerConflict("app-a", "/tmp/app-a")
	if err != nil || !proceed {
		t.Fatalf("期望 server 子进程直接放行，得到 proceed=%v err=%v", proceed, err)
	}
	if called {
		t.Fatal("server 托管子进程不应查询冲突")
	}
}

func TestResolveServerConflict_DeployingBlocksWithoutPrompt(t *testing.T) {
	saveConflictHooks(t)
	t.Setenv(server.EnvServerTaskID, "")

	findActiveServerTask = func(projectName, root, authToken string) (*server.ActiveTaskInfo, error) {
		return &server.ActiveTaskInfo{
			BaseURL: "http://127.0.0.1:8999",
			Task: server.Task{
				ID:        "app-a-001",
				Project:   "app-a",
				Target:    "latest",
				Phase:     server.PhaseDeploying,
				StartedAt: time.Now().Add(-10 * time.Second),
			},
		}, nil
	}
	promptCalled := false
	selectConflictAction = func(message string, options []ui.SelectOption) (int, error) {
		promptCalled = true
		return 1, nil
	}
	cancelCalled := false
	cancelServerTask = func(baseURL, taskID, authToken string) error {
		cancelCalled = true
		return nil
	}

	proceed, err := resolveServerConflict("app-a", "/tmp/app-a")
	if proceed || err == nil {
		t.Fatalf("deploying 阶段应直接拒绝，得到 proceed=%v err=%v", proceed, err)
	}
	if !strings.Contains(err.Error(), "正式部署阶段") {
		t.Fatalf("错误信息不明确: %v", err)
	}
	if promptCalled || cancelCalled {
		t.Fatal("deploying 阶段不应弹出选择或发起取消")
	}
}

func TestResolveServerConflict_DownloadingExitChoice(t *testing.T) {
	saveConflictHooks(t)
	t.Setenv(server.EnvServerTaskID, "")
	isInteractiveTTY = func() bool { return true }

	findActiveServerTask = func(projectName, root, authToken string) (*server.ActiveTaskInfo, error) {
		return &server.ActiveTaskInfo{
			BaseURL: "http://127.0.0.1:8999",
			Task: server.Task{
				ID:        "app-a-002",
				Project:   "app-a",
				Target:    "v1.0.0",
				Phase:     server.PhaseDownloading,
				StartedAt: time.Now().Add(-3 * time.Second),
			},
		}, nil
	}
	selectConflictAction = func(message string, options []ui.SelectOption) (int, error) {
		if len(options) != 2 {
			t.Fatalf("期望 2 个选项，得到 %d", len(options))
		}
		return 0, nil // 选择“退出”
	}
	cancelCalled := false
	cancelServerTask = func(baseURL, taskID, authToken string) error {
		cancelCalled = true
		return nil
	}

	proceed, err := resolveServerConflict("app-a", "/tmp/app-a")
	if err != nil || proceed {
		t.Fatalf("选择退出应返回 proceed=false, err=nil，得到 proceed=%v err=%v", proceed, err)
	}
	if cancelCalled {
		t.Fatal("选择退出不应调用取消接口")
	}
}

func TestResolveServerConflict_DownloadingCancelChoice(t *testing.T) {
	saveConflictHooks(t)
	t.Setenv(server.EnvServerTaskID, "")
	isInteractiveTTY = func() bool { return true }

	findActiveServerTask = func(projectName, root, authToken string) (*server.ActiveTaskInfo, error) {
		return &server.ActiveTaskInfo{
			BaseURL: "http://127.0.0.1:8999",
			Task: server.Task{
				ID:        "app-a-003",
				Project:   "app-a",
				Target:    "latest",
				Phase:     server.PhaseDownloading,
				StartedAt: time.Now().Add(-5 * time.Second),
			},
		}, nil
	}
	selectConflictAction = func(message string, options []ui.SelectOption) (int, error) {
		return 1, nil // 选择“取消后台部署任务，立即执行本次部署”
	}
	var cancelledID string
	cancelServerTask = func(baseURL, taskID, authToken string) error {
		cancelledID = taskID
		return nil
	}

	proceed, err := resolveServerConflict("app-a", "/tmp/app-a")
	if err != nil || !proceed {
		t.Fatalf("取消成功后应继续部署，得到 proceed=%v err=%v", proceed, err)
	}
	if cancelledID != "app-a-003" {
		t.Fatalf("期望取消 app-a-003，实际 %q", cancelledID)
	}
}

func TestResolveServerConflict_DownloadingCancelRace(t *testing.T) {
	saveConflictHooks(t)
	t.Setenv(server.EnvServerTaskID, "")
	isInteractiveTTY = func() bool { return true }

	findActiveServerTask = func(projectName, root, authToken string) (*server.ActiveTaskInfo, error) {
		return &server.ActiveTaskInfo{
			BaseURL: "http://127.0.0.1:8999",
			Task: server.Task{
				ID:        "app-a-004",
				Project:   "app-a",
				Phase:     server.PhaseDownloading,
				StartedAt: time.Now().Add(-5 * time.Second),
			},
		}, nil
	}
	selectConflictAction = func(message string, options []ui.SelectOption) (int, error) {
		return 1, nil
	}
	cancelServerTask = func(baseURL, taskID, authToken string) error {
		return server.ErrTaskNotCancellable
	}

	proceed, err := resolveServerConflict("app-a", "/tmp/app-a")
	if proceed || err == nil {
		t.Fatalf("临界点进入部署阶段应中止 CLI 部署，得到 proceed=%v err=%v", proceed, err)
	}
	if !strings.Contains(err.Error(), "正式部署阶段") {
		t.Fatalf("期望提示已进入正式部署阶段，得到 %v", err)
	}
}

func TestResolveServerConflict_NonTTYBlocks(t *testing.T) {
	saveConflictHooks(t)
	t.Setenv(server.EnvServerTaskID, "")
	isInteractiveTTY = func() bool { return false }

	findActiveServerTask = func(projectName, root, authToken string) (*server.ActiveTaskInfo, error) {
		return &server.ActiveTaskInfo{
			BaseURL: "http://127.0.0.1:8999",
			Task: server.Task{
				ID:        "app-a-005",
				Project:   "app-a",
				Phase:     server.PhaseDownloading,
				StartedAt: time.Now().Add(-2 * time.Second),
			},
		}, nil
	}
	selectConflictAction = func(message string, options []ui.SelectOption) (int, error) {
		return 0, errors.New("should not be called")
	}

	proceed, err := resolveServerConflict("app-a", "/tmp/app-a")
	if proceed || err == nil {
		t.Fatalf("非交互终端应直接报错退出，得到 proceed=%v err=%v", proceed, err)
	}
}
