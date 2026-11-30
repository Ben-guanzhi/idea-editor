package main

import (
	"fmt"
	"os/exec"
	"sync"

	"github.com/wailsapp/wails/v3/pkg/application"
)

type RunProcess struct {
	ID      string `json:"id"`
	Cmd     string `json:"cmd"`
	Dir     string `json:"dir"`
	Status  string `json:"status"`
}

var (
	runMu       sync.Mutex
	runProcs    = map[string]*exec.Cmd{}
	runSeq      int
)

func (s *IDEService) StartRun(dir, command string, args []string) (string, error) {
	runMu.Lock()
	runSeq++
	id := fmt.Sprintf("run-%d", runSeq)
	runMu.Unlock()

	cmd := exec.Command(command, args...)
	cmd.Dir = dir
	stdout, _ := cmd.StdoutPipe()
	stderr, _ := cmd.StderrPipe()

	if err := cmd.Start(); err != nil {
		return "", err
	}

	runMu.Lock()
	runProcs[id] = cmd
	runMu.Unlock()

	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := stdout.Read(buf)
			if n > 0 {
				emitRunOutput(id, string(buf[:n]))
			}
			if err != nil {
				break
			}
		}
	}()
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := stderr.Read(buf)
			if n > 0 {
				emitRunOutput(id, string(buf[:n]))
			}
			if err != nil {
				break
			}
		}
	}()
	go func() {
		err := cmd.Wait()
		runMu.Lock()
		delete(runProcs, id)
		runMu.Unlock()
		status := "finished"
		if err != nil {
			status = "failed: " + err.Error()
		}
		if app := application.Get(); app != nil {
			_ = app.Event.Emit("run:done", map[string]string{"id": id, "status": status})
		}
	}()

	if app := application.Get(); app != nil {
		_ = app.Event.Emit("run:started", map[string]string{"id": id, "cmd": command})
	}
	return id, nil
}

func emitRunOutput(id, text string) {
	if app := application.Get(); app != nil {
		_ = app.Event.Emit("run:output", map[string]string{"id": id, "text": text})
	}
}

func (s *IDEService) StopRun(id string) error {
	runMu.Lock()
	cmd, ok := runProcs[id]
	runMu.Unlock()
	if !ok {
		return fmt.Errorf("process not found: %s", id)
	}
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	return nil
}

func (s *IDEService) ListRuns() []RunProcess {
	runMu.Lock()
	defer runMu.Unlock()
	var out []RunProcess
	for id, cmd := range runProcs {
		out = append(out, RunProcess{ID: id, Status: "running", Cmd: cmd.Path})
	}
	return out
}
