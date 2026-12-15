package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"

	"github.com/AaronConlon/upy/internal/log"
)

type Worker struct {
	taskMgr       *TaskManager
	serverOut     io.Writer
	maxLogHistory int
	customBinary  string        // 测试时可注入 mock 二进制
	serverBaseURL func() string // 返回本机回环服务地址，用于子进程阶段上报
}

func NewWorker(taskMgr *TaskManager, serverOut io.Writer, maxLogHistory int) *Worker {
	if maxLogHistory <= 0 {
		maxLogHistory = 30
	}
	return &Worker{
		taskMgr:       taskMgr,
		serverOut:     serverOut,
		maxLogHistory: maxLogHistory,
	}
}

func (w *Worker) RunDeploy(ctx context.Context, task *Task) {
	logger, err := NewTaskLogger(task.Project, task.ID, w.serverOut)
	if err != nil {
		w.taskMgr.FinishTask(task.ID, 1, fmt.Errorf("创建日志分流器失败: %w", err))
		return
	}
	defer logger.Close()

	exe := w.customBinary
	if exe == "" {
		if curExe, err := os.Executable(); err == nil && curExe != "" {
			exe = curExe
		} else {
			exe = "upy"
		}
	}

	var args []string
	if task.Target != "" && task.Target != "latest" {
		args = []string{"release", task.Target, "--root", task.Root}
	} else {
		args = []string{"deploy", task.Project}
	}
	if task.Force {
		args = append(args, "--force")
	}
	if task.Verbose {
		args = append(args, "--verbose")
	}

	header := fmt.Sprintf("[%s] 开始执行部署任务 (TaskID: %s, 项目: %s, 目标: %s)\n",
		time.Now().Format("2006-01-02 15:04:05"), task.ID, task.Project, task.Target)
	_, _ = logger.Write([]byte(header))

	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Stdout = logger
	cmd.Stderr = logger
	cmd.WaitDelay = 3 * time.Second
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return terminateProcess(cmd.Process.Pid)
	}
	// 注入终端彩色支持，以及 server 任务元数据（防子进程自检 + 阶段原子上报）
	env := append(os.Environ(),
		"TERM=xterm-256color",
		EnvServerTaskID+"="+task.ID,
	)
	if tok := w.taskMgr.TaskToken(task.ID); tok != "" {
		env = append(env, EnvServerTaskToken+"="+tok)
	}
	if w.serverBaseURL != nil {
		if baseURL := w.serverBaseURL(); baseURL != "" {
			env = append(env, EnvServerURL+"="+baseURL)
		}
	}
	cmd.Env = env

	runErr := cmd.Run()
	exitCode := 0
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = 1
		}
	}

	if errors.Is(ctx.Err(), context.Canceled) {
		cancelNote := fmt.Sprintf("\n[%s] 部署任务已被外部请求终止 (TaskID: %s)\n",
			time.Now().Format("2006-01-02 15:04:05"), task.ID)
		_, _ = logger.Write([]byte(cancelNote))
	}

	footer := fmt.Sprintf("\n[%s] 部署任务结束 (退出码: %d)\n",
		time.Now().Format("2006-01-02 15:04:05"), exitCode)
	_, _ = logger.Write([]byte(footer))

	w.taskMgr.FinishTask(task.ID, exitCode, runErr)

	// 任务结束后自动轮转清理历史日志
	if _, pruneErr := PruneProjectLogs(task.Project, w.maxLogHistory); pruneErr != nil && w.serverOut != nil {
		fmt.Fprintf(w.serverOut, "[upy-server] 轮转清理 %s 历史日志失败: %v\n", task.Project, pruneErr)
	}

	if w.serverOut != nil {
		statusStr := log.Green("成功")
		if errors.Is(ctx.Err(), context.Canceled) {
			statusStr = log.Yellow("已取消")
		} else if exitCode != 0 || runErr != nil {
			statusStr = log.Red("失败")
		}
		fmt.Fprintf(w.serverOut, "[upy-server] 任务 %s 执行完毕: %s\n", task.ID, statusStr)
	}
}
