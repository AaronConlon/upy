package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/AaronConlon/upy/internal/config"
)

const (
	EnvServerTaskID    = "UPY_SERVER_TASK_ID"
	EnvServerTaskToken = "UPY_SERVER_TASK_TOKEN"
	EnvServerURL       = "UPY_SERVER_URL"
	HeaderTaskToken    = "X-Upy-Task-Token"
)

// ActiveTaskInfo 表示本机 upy server 上正在执行的同项目任务信息。
type ActiveTaskInfo struct {
	BaseURL string
	Task    Task
	LogURL  string
}

// IsServerManagedProcess 判断当前进程是否由 upy server 的 Worker 拉起。
func IsServerManagedProcess() bool {
	return strings.TrimSpace(os.Getenv(EnvServerTaskID)) != ""
}

// ReportPhaseDeploying 在 upy server 托管的子进程完成 bundle 下载、即将进入正式部署阶段前调用。
// 若后台任务在此临界点已被 CLI 取消，返回 ErrTaskCancelled，阻止子进程继续进入 DeployBundle。
func ReportPhaseDeploying() error {
	taskID := strings.TrimSpace(os.Getenv(EnvServerTaskID))
	taskToken := strings.TrimSpace(os.Getenv(EnvServerTaskToken))
	baseURL := strings.TrimRight(strings.TrimSpace(os.Getenv(EnvServerURL)), "/")
	if taskID == "" || taskToken == "" || baseURL == "" {
		return nil
	}

	payload, _ := json.Marshal(map[string]any{"phase": PhaseDeploying})
	endpoint := fmt.Sprintf("%s/api/v1/tasks/%s/phase", baseURL, url.PathEscape(taskID))
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(HeaderTaskToken, taskToken)

	httpClient := &http.Client{Timeout: 3 * time.Second}
	resp, err := httpClient.Do(req)
	if err != nil {
		// 本地回环上报异常时不阻塞正常部署，由项目锁兜底
		return nil
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusConflict {
		return ErrTaskCancelled
	}
	return nil
}

// FindActiveTask 探测本机 upy server 是否正在后台部署指定项目。
// 若 server 未运行、不可达或无活跃任务，返回 (nil, nil)（尽力而为，不阻塞 CLI）。
func FindActiveTask(projectName, root, authToken string) (*ActiveTaskInfo, error) {
	baseURL := resolveLocalServerBaseURL()
	if baseURL == "" {
		return nil, nil
	}
	return findActiveTaskAt(baseURL, projectName, root, authToken)
}

func findActiveTaskAt(baseURL, projectName, root, authToken string) (*ActiveTaskInfo, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		return nil, nil
	}
	projectSegment := strings.TrimSpace(projectName)
	if projectSegment == "" {
		projectSegment = "_"
	}

	u, err := url.Parse(fmt.Sprintf("%s/api/v1/projects/%s/active-task", baseURL, url.PathEscape(projectSegment)))
	if err != nil {
		return nil, nil
	}
	if strings.TrimSpace(root) != "" {
		absRoot, absErr := filepath.Abs(root)
		if absErr == nil {
			q := u.Query()
			q.Set("root", absRoot)
			u.RawQuery = q.Encode()
		}
	}

	req, err := http.NewRequest(http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, nil
	}
	if tok := strings.TrimSpace(authToken); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}

	httpClient := &http.Client{Timeout: 800 * time.Millisecond}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, nil
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, nil
	}

	var body struct {
		Code   int    `json:"code"`
		Active bool   `json:"active"`
		Task   *Task  `json:"task"`
		LogURL string `json:"log_url"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, nil
	}
	if !body.Active || body.Task == nil {
		return nil, nil
	}

	return &ActiveTaskInfo{
		BaseURL: baseURL,
		Task:    *body.Task,
		LogURL:  body.LogURL,
	}, nil
}

// CancelActiveTask 请求本机 upy server 终止处于下载阶段的后台任务，并等待其退出。
func CancelActiveTask(baseURL, taskID, authToken string) error {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	endpoint := fmt.Sprintf("%s/api/v1/tasks/%s/cancel", baseURL, url.PathEscape(taskID))
	req, err := http.NewRequest(http.MethodPost, endpoint, nil)
	if err != nil {
		return err
	}
	if tok := strings.TrimSpace(authToken); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}

	httpClient := &http.Client{Timeout: 15 * time.Second}
	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("请求终止后台任务失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusOK {
		return nil
	}

	var errResp JSONResponse
	_ = json.NewDecoder(resp.Body).Decode(&errResp)
	if resp.StatusCode == http.StatusConflict {
		return ErrTaskNotCancellable
	}
	if resp.StatusCode == http.StatusNotFound {
		// 任务已经结束退出
		return nil
	}
	if errResp.Error != "" {
		return fmt.Errorf("终止后台任务失败 (%d): %s", resp.StatusCode, errResp.Error)
	}
	return fmt.Errorf("终止后台任务失败 (HTTP %d)", resp.StatusCode)
}

func resolveLocalServerBaseURL() string {
	if override := strings.TrimSpace(os.Getenv(EnvServerURL)); override != "" {
		return strings.TrimRight(override, "/")
	}
	if info, err := ReadPIDInfo(); err == nil && info != nil && isProcessAlive(info.PID) && info.Listen != "" {
		return normalizeLoopbackBaseURL(info.Listen)
	}
	if userCfg, err := config.LoadUserConfig(); err == nil && userCfg != nil {
		return normalizeLoopbackBaseURL(userCfg.Server.EffectiveListen())
	}
	return normalizeLoopbackBaseURL("127.0.0.1:8999")
}

func normalizeLoopbackBaseURL(addr string) string {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return ""
	}
	if strings.HasPrefix(addr, "http://") || strings.HasPrefix(addr, "https://") {
		return strings.TrimRight(addr, "/")
	}
	switch {
	case strings.HasPrefix(addr, ":"):
		addr = "127.0.0.1" + addr
	case strings.HasPrefix(addr, "0.0.0.0:"):
		addr = "127.0.0.1" + strings.TrimPrefix(addr, "0.0.0.0")
	case strings.HasPrefix(addr, "[::]:"):
		addr = "127.0.0.1" + strings.TrimPrefix(addr, "[::]")
	case strings.HasPrefix(addr, ":::"):
		addr = "127.0.0.1:" + strings.TrimPrefix(addr, ":::")
	}
	return "http://" + addr
}
