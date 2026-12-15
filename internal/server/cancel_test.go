package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/AaronConlon/upy/internal/config"
)

func TestTaskPhaseAndCancelLifecycle(t *testing.T) {
	tm := NewTaskManager()

	// 1. 新建任务默认处于 downloading 阶段，允许终止
	task, err := tm.CreateTask("app-a", "/tmp/app-a", "latest", false, "/tmp/a.log")
	if err != nil {
		t.Fatalf("CreateTask 失败: %v", err)
	}
	if task.Phase != PhaseDownloading {
		t.Fatalf("期望初始阶段为 downloading，得到 %q", task.Phase)
	}

	ctx, cancel := context.WithCancel(context.Background())
	tm.AttachCancel(task.ID, cancel)

	// 错误 token 不允许切换阶段
	if err := tm.TransitionPhase(task.ID, "wrong-token", PhaseDeploying); !errors.Is(err, ErrInvalidTaskToken) {
		t.Fatalf("期望 ErrInvalidTaskToken，得到 %v", err)
	}

	// 在下载阶段取消任务
	done, err := tm.CancelDownloadingTask(task.ID)
	if err != nil {
		t.Fatalf("下载阶段应允许取消，得到 %v", err)
	}
	select {
	case <-ctx.Done():
	default:
		t.Fatal("CancelDownloadingTask 应触发 context 取消")
	}

	// 已被取消后，临界点上报切换为 deploying 必须被拒绝
	tok := tm.TaskToken(task.ID)
	if err := tm.TransitionPhase(task.ID, tok, PhaseDeploying); !errors.Is(err, ErrTaskCancelled) {
		t.Fatalf("取消后切换阶段应返回 ErrTaskCancelled，得到 %v", err)
	}

	tm.FinishTask(task.ID, 1, context.Canceled)
	select {
	case <-done:
	default:
		t.Fatal("FinishTask 应关闭 done 通道")
	}

	finished, ok := tm.Get(task.ID)
	if !ok || finished.Status != StatusCancelled {
		t.Fatalf("期望任务状态为 cancelled，得到 %+v", finished)
	}

	// 2. 已进入 deploying 阶段的任务不允许终止
	task2, err := tm.CreateTask("app-a", "/tmp/app-a", "v1.2.0", false, "/tmp/a2.log")
	if err != nil {
		t.Fatalf("第二次 CreateTask 失败: %v", err)
	}
	if err := tm.TransitionPhase(task2.ID, tm.TaskToken(task2.ID), PhaseDeploying); err != nil {
		t.Fatalf("切换 deploying 失败: %v", err)
	}
	if _, err := tm.CancelDownloadingTask(task2.ID); !errors.Is(err, ErrTaskNotCancellable) {
		t.Fatalf("deploying 阶段取消应返回 ErrTaskNotCancellable，得到 %v", err)
	}
	tm.FinishTask(task2.ID, 0, nil)
}

func TestServerActiveTaskAndCancelAPI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("mock shell script test runs on unix")
	}

	tmpDir := t.TempDir()
	t.Setenv("UPY_CONFIG", filepath.Join(tmpDir, "config.yaml"))

	projRoot := filepath.Join(tmpDir, "proj-a")
	if err := os.MkdirAll(projRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projRoot, "deploy.yaml"), []byte("name: proj-a\nrelease:\n  provider: github\n  repository: owner/proj-a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveLocalProject("proj-a", projRoot); err != nil {
		t.Fatal(err)
	}

	const token = "test-global-token"
	srv := NewServer(config.ServerConfig{Token: token}, nil)
	mux := http.NewServeMux()
	srv.registerRoutes(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()
	srv.worker.serverBaseURL = func() string { return ts.URL }

	// 场景 1: 下载阶段阻塞，CLI 可以查到并终止
	downloadScript := filepath.Join(tmpDir, "mock-downloading.sh")
	if err := os.WriteFile(downloadScript, []byte("#!/bin/sh\ntrap 'exit 0' TERM INT\nsleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	srv.SetCustomBinary(downloadScript)

	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/webhook/proj-a", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("触发 webhook 失败: %v", err)
	}
	var whResp struct {
		TaskID string `json:"task_id"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&whResp)
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted || whResp.TaskID == "" {
		t.Fatalf("期望 202 和 task_id，得到 %d / %q", resp.StatusCode, whResp.TaskID)
	}

	active, err := findActiveTaskAt(ts.URL, "proj-a", projRoot, token)
	if err != nil || active == nil {
		t.Fatalf("期望查到活跃任务，得到 active=%v err=%v", active, err)
	}
	if active.Task.Phase != PhaseDownloading {
		t.Fatalf("期望阶段 downloading，得到 %q", active.Task.Phase)
	}

	if err := CancelActiveTask(ts.URL, active.Task.ID, token); err != nil {
		t.Fatalf("下载阶段终止应成功，得到: %v", err)
	}

	got, ok := srv.taskMgr.Get(whResp.TaskID)
	if !ok || got.Status != StatusCancelled {
		t.Fatalf("期望终止后状态为 cancelled，得到 %+v", got)
	}

	// 场景 2: 进入 deploying 阶段后，不允许终止
	deployScript := filepath.Join(tmpDir, "mock-deploying.sh")
	scriptBody := `#!/bin/sh
curl -sS -X POST "$UPY_SERVER_URL/api/v1/tasks/$UPY_SERVER_TASK_ID/phase" \
  -H "Content-Type: application/json" \
  -H "X-Upy-Task-Token: $UPY_SERVER_TASK_TOKEN" \
  -d '{"phase":"deploying"}' >/dev/null
sleep 2
`
	if err := os.WriteFile(deployScript, []byte(scriptBody), 0o755); err != nil {
		t.Fatal(err)
	}
	srv.SetCustomBinary(deployScript)

	req2, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/webhook/proj-a", nil)
	req2.Header.Set("Authorization", "Bearer "+token)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatalf("第二次触发 webhook 失败: %v", err)
	}
	var whResp2 struct {
		TaskID string `json:"task_id"`
	}
	_ = json.NewDecoder(resp2.Body).Decode(&whResp2)
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusAccepted {
		t.Fatalf("期望 202，得到 %d", resp2.StatusCode)
	}

	// 等待子进程上报 deploying 阶段
	deadline := time.Now().Add(5 * time.Second)
	var active2 *ActiveTaskInfo
	for time.Now().Before(deadline) {
		active2, _ = findActiveTaskAt(ts.URL, "proj-a", projRoot, token)
		if active2 != nil && active2.Task.Phase == PhaseDeploying {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if active2 == nil || active2.Task.Phase != PhaseDeploying {
		t.Fatalf("期望任务进入 deploying 阶段，得到 %+v", active2)
	}

	if err := CancelActiveTask(ts.URL, active2.Task.ID, token); !errors.Is(err, ErrTaskNotCancellable) {
		t.Fatalf("deploying 阶段终止应返回 ErrTaskNotCancellable，得到: %v", err)
	}

	// 等待第二个任务自然结束，避免测试结束后仍写临时目录
	waitDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(waitDeadline) {
		if _, busy := srv.taskMgr.GetActiveTask("proj-a"); !busy {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
}
