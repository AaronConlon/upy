package server

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"github.com/AaronConlon/upy/internal/config"
)

var (
	ErrProjectBusy        = errors.New("该项目当前已有正在执行的部署任务")
	ErrTaskNotFound       = errors.New("任务未找到")
	ErrTaskNotCancellable = errors.New("后台任务已完成下载并进入正式部署阶段，无法终止")
	ErrTaskCancelled      = errors.New("后台部署任务已被终止")
	ErrInvalidTaskToken   = errors.New("无效的任务内部凭证")
)

type TaskStatus string

const (
	StatusQueued    TaskStatus = "queued"
	StatusRunning   TaskStatus = "running"
	StatusSuccess   TaskStatus = "success"
	StatusFailed    TaskStatus = "failed"
	StatusTimeout   TaskStatus = "timeout"
	StatusCancelled TaskStatus = "cancelled"
)

type TaskPhase string

const (
	PhaseDownloading TaskPhase = "downloading"
	PhaseDeploying   TaskPhase = "deploying"
)

type Task struct {
	ID         string     `json:"id"`
	Project    string     `json:"project"`
	Root       string     `json:"root"`
	Target     string     `json:"target"`
	Force      bool       `json:"force"`
	Verbose    bool       `json:"verbose"`
	Status     TaskStatus `json:"status"`
	Phase      TaskPhase  `json:"phase,omitempty"`
	ExitCode   int        `json:"exit_code"`
	LogFile    string     `json:"log_file"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	Duration   string     `json:"duration,omitempty"`
	Error      string     `json:"error,omitempty"`
}

type taskControl struct {
	cancel    context.CancelFunc
	done      chan struct{}
	cancelled bool
	token     string
}

type TaskManager struct {
	mu             sync.RWMutex
	tasks          map[string]*Task
	activeProjects map[string]string       // projectName -> taskID
	controls       map[string]*taskControl // taskID -> runtime control
}

func NewTaskManager() *TaskManager {
	return &TaskManager{
		tasks:          make(map[string]*Task),
		activeProjects: make(map[string]string),
		controls:       make(map[string]*taskControl),
	}
}

func (tm *TaskManager) CreateTask(project, root, target string, force bool, logFile string, verbose ...bool) (*Task, error) {
	tm.mu.Lock()
	defer tm.mu.Unlock()

	if activeID, busy := tm.activeProjects[project]; busy {
		return nil, fmt.Errorf("%w (活跃任务 ID: %s)", ErrProjectBusy, activeID)
	}

	taskID := fmt.Sprintf("%s-%s-%s", project, time.Now().Format("20060102-150405"), randomSuffix(4))
	if logFile == "" {
		logFile = filepath.Join(config.UserDataDir(), "logs", project, taskID+".log")
	}
	isVerbose := false
	if len(verbose) > 0 && verbose[0] {
		isVerbose = true
	}
	t := &Task{
		ID:        taskID,
		Project:   project,
		Root:      root,
		Target:    target,
		Force:     force,
		Verbose:   isVerbose,
		Status:    StatusRunning,
		Phase:     PhaseDownloading,
		LogFile:   logFile,
		StartedAt: time.Now(),
	}

	tm.tasks[taskID] = t
	tm.activeProjects[project] = taskID
	tm.controls[taskID] = &taskControl{
		done:  make(chan struct{}),
		token: randomSuffix(16),
	}
	cp := *t
	return &cp, nil
}

// AttachCancel 绑定任务的取消函数；若在此前已被取消，立即触发 cancel。
func (tm *TaskManager) AttachCancel(id string, cancel context.CancelFunc) {
	tm.mu.Lock()
	ctrl, ok := tm.controls[id]
	if !ok {
		tm.mu.Unlock()
		return
	}
	ctrl.cancel = cancel
	alreadyCancelled := ctrl.cancelled
	tm.mu.Unlock()

	if alreadyCancelled && cancel != nil {
		cancel()
	}
}

// TaskToken 返回指定活跃任务的内部回调凭证。
func (tm *TaskManager) TaskToken(id string) string {
	tm.mu.RLock()
	defer tm.mu.RUnlock()
	if ctrl, ok := tm.controls[id]; ok {
		return ctrl.token
	}
	return ""
}

// TransitionPhase 原子切换活跃任务阶段（例如 downloading -> deploying）。
// 若任务已被取消，返回 ErrTaskCancelled，阻止子进程进入正式部署阶段。
func (tm *TaskManager) TransitionPhase(id, token string, phase TaskPhase) error {
	tm.mu.Lock()
	defer tm.mu.Unlock()

	t, ok := tm.tasks[id]
	if !ok {
		return ErrTaskNotFound
	}
	ctrl, active := tm.controls[id]
	if !active || tm.activeProjects[t.Project] != id {
		if t.Status == StatusCancelled {
			return ErrTaskCancelled
		}
		return ErrTaskNotFound
	}
	if token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(ctrl.token)) != 1 {
		return ErrInvalidTaskToken
	}
	if ctrl.cancelled {
		return ErrTaskCancelled
	}
	t.Phase = phase
	return nil
}

// CancelDownloadingTask 仅允许在下载阶段终止活跃任务。
// 返回等待任务退出的 done 通道；若任务已进入部署阶段，返回 ErrTaskNotCancellable。
func (tm *TaskManager) CancelDownloadingTask(id string) (<-chan struct{}, error) {
	tm.mu.Lock()
	t, ok := tm.tasks[id]
	if !ok {
		tm.mu.Unlock()
		return nil, ErrTaskNotFound
	}
	ctrl, active := tm.controls[id]
	if !active || tm.activeProjects[t.Project] != id {
		tm.mu.Unlock()
		return nil, ErrTaskNotFound
	}
	if ctrl.cancelled {
		done := ctrl.done
		tm.mu.Unlock()
		return done, nil
	}
	if t.Phase != PhaseDownloading {
		tm.mu.Unlock()
		return nil, ErrTaskNotCancellable
	}
	ctrl.cancelled = true
	cancel := ctrl.cancel
	done := ctrl.done
	tm.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	return done, nil
}

func (tm *TaskManager) FinishTask(id string, exitCode int, err error) {
	tm.mu.Lock()
	defer tm.mu.Unlock()

	t, ok := tm.tasks[id]
	if !ok {
		return
	}

	ctrl := tm.controls[id]
	now := time.Now()
	t.FinishedAt = &now
	t.Duration = now.Sub(t.StartedAt).Round(time.Millisecond).String()
	t.ExitCode = exitCode

	if ctrl != nil && ctrl.cancelled {
		t.Status = StatusCancelled
		t.Error = "已被本地 CLI 部署任务终止"
	} else if err != nil {
		t.Status = StatusFailed
		t.Error = err.Error()
	} else if exitCode != 0 {
		t.Status = StatusFailed
		t.Error = fmt.Sprintf("进程非零退出码 (%d)", exitCode)
	} else {
		t.Status = StatusSuccess
	}

	delete(tm.activeProjects, t.Project)
	if ctrl != nil {
		close(ctrl.done)
		delete(tm.controls, id)
	}
}

func (tm *TaskManager) Get(id string) (*Task, bool) {
	tm.mu.RLock()
	defer tm.mu.RUnlock()
	t, ok := tm.tasks[id]
	if !ok {
		return nil, false
	}
	// 返回浅拷贝避免外部读写竞争
	cp := *t
	return &cp, true
}

func (tm *TaskManager) GetActiveTask(project string) (*Task, bool) {
	tm.mu.RLock()
	defer tm.mu.RUnlock()
	taskID, ok := tm.activeProjects[project]
	if !ok {
		return nil, false
	}
	t, ok := tm.tasks[taskID]
	if !ok {
		return nil, false
	}
	cp := *t
	return &cp, true
}

// GetActiveTaskByRoot 按项目根目录绝对路径查找活跃任务。
func (tm *TaskManager) GetActiveTaskByRoot(root string) (*Task, bool) {
	absTarget, err := filepath.Abs(root)
	if err != nil || absTarget == "" {
		return nil, false
	}
	tm.mu.RLock()
	defer tm.mu.RUnlock()
	for _, taskID := range tm.activeProjects {
		t, ok := tm.tasks[taskID]
		if !ok || t.Root == "" {
			continue
		}
		absTaskRoot, err := filepath.Abs(t.Root)
		if err == nil && absTaskRoot == absTarget {
			cp := *t
			return &cp, true
		}
	}
	return nil, false
}

func (tm *TaskManager) List() []*Task {
	tm.mu.RLock()
	defer tm.mu.RUnlock()
	res := make([]*Task, 0, len(tm.tasks))
	for _, t := range tm.tasks {
		cp := *t
		res = append(res, &cp)
	}
	return res
}

func randomSuffix(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%04x", time.Now().UnixNano()%0xffff)
	}
	return hex.EncodeToString(b)
}
