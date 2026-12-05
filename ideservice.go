package main

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/example/idea-editor/internal/app/projectindex"
	"github.com/example/idea-editor/internal/app/saveflow"
)

// IDEService exposes IDE operations to the frontend.
type IDEService struct {
	// lspClient holds a connected LSP client, if any.
	lspClient *LSPClient
	// index owns the open project's file index and watcher (see
	// internal/app/projectindex); the transport methods delegate to it.
	index *projectindex.Service
	// save orchestrates the guarded save chain (see internal/app/saveflow).
	save *saveflow.Service
}

// NewIDEService creates a new service around the assembled app services.
func NewIDEService(index *projectindex.Service, save *saveflow.Service) *IDEService {
	return &IDEService{lspClient: nil, index: index, save: save}
}

// DebugSession manages a Java debug session state.
type DebugSession struct {
	ProjectPath string
	Cmd         *exec.Cmd
	Breakpoints map[string]bool // file:line -> has breakpoint
	Mu          sync.Mutex
}

// Package-level debug state.
var (
	debugMu       sync.Mutex
	debugRunning  bool
	debugSessions map[string]*DebugSession
)

// ---- File system ----

type FileNode struct {
	Name     string     `json:"name"`
	Path     string     `json:"path"`
	IsDir    bool       `json:"isDir"`
	Children []FileNode `json:"children,omitempty"`
}

func (s *IDEService) ReadDirTree(root string, maxDepth int) (FileNode, error) {
	if maxDepth <= 0 {
		maxDepth = 4
	}
	return readDirNode(root, 0, maxDepth), nil
}

func readDirNode(path string, depth, maxDepth int) FileNode {
	info, err := os.Stat(path)
	name := filepath.Base(path)
	node := FileNode{Name: name, Path: path}
	if err != nil {
		return node
	}
	if !info.IsDir() {
		node.IsDir = false
		return node
	}
	node.IsDir = true
	if depth >= maxDepth {
		return node
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return node
	}
	var children []FileNode
	for _, e := range entries {
		n := e.Name()
		if strings.HasPrefix(n, ".") && n != "." {
			continue
		}
		if n == "node_modules" || n == "target" || n == "dist" || n == "build" {
			continue
		}
		child := readDirNode(filepath.Join(path, n), depth+1, maxDepth)
		children = append(children, child)
	}
	sort.Slice(children, func(i, j int) bool {
		if children[i].IsDir != children[j].IsDir {
			return children[i].IsDir
		}
		return strings.ToLower(children[i].Name) < strings.ToLower(children[j].Name)
	})
	node.Children = children
	return node
}

// Editor file guards: keep the webview responsive and never feed binary data
// into CodeMirror.
const (
	maxEditorFileSize = 2 << 20 // 2 MiB
	binarySniffLen    = 8000
)

func (s *IDEService) ReadFile(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	name := filepath.Base(path)
	if info.IsDir() {
		return "", fmt.Errorf("%s is a directory", name)
	}
	if info.Size() > maxEditorFileSize {
		return "", fmt.Errorf("%s is %s, over the %s editor limit", name, humanSize(info.Size()), humanSize(maxEditorFileSize))
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sniff := b
	if len(sniff) > binarySniffLen {
		sniff = sniff[:binarySniffLen]
	}
	if bytes.IndexByte(sniff, 0) >= 0 {
		return "", fmt.Errorf("%s looks like a binary file", name)
	}
	return string(b), nil
}

func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for n/div >= unit && exp < 3 {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGT"[exp])
}

func (s *IDEService) WriteFile(path string, content string) error {
	// The save service snapshots the replaced content into local history
	// before overwriting (best effort) and touches the file index after.
	return s.save.Write(path, content)
}

func (s *IDEService) CreateFile(path string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	s.index.Touch(path)
	return nil
}

func (s *IDEService) CreateDir(path string) error {
	return os.MkdirAll(path, 0755)
}

func (s *IDEService) DeletePath(path string) error {
	if err := os.RemoveAll(path); err != nil {
		return err
	}
	s.index.Invalidate()
	return nil
}

func (s *IDEService) RenamePath(oldPath, newPath string) error {
	if err := os.Rename(oldPath, newPath); err != nil {
		return err
	}
	s.index.Invalidate()
	return nil
}

// ---- Git (exec git) ----

func runGit(dir string, args ...string) (string, string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	return out.String(), errb.String(), err
}

func (s *IDEService) GitStatus(repo string) (string, error) {
	out, errb, err := runGit(repo, "status", "--porcelain=v1", "-uall")
	if err != nil {
		return "", fmt.Errorf("%s: %w", strings.TrimSpace(errb), err)
	}
	return out, nil
}

func (s *IDEService) GitDiff(repo, path string, staged bool) (string, error) {
	args := []string{"diff"}
	if staged {
		args = append(args, "--cached")
	}
	if path != "" {
		args = append(args, "--", path)
	}
	out, errb, err := runGit(repo, args...)
	if err != nil {
		return "", fmt.Errorf("%s: %w", strings.TrimSpace(errb), err)
	}
	return out, nil
}

func (s *IDEService) GitStage(repo string, paths []string) error {
	args := append([]string{"add"}, paths...)
	if len(paths) == 0 {
		args = []string{"add", "-A"}
	}
	_, errb, err := runGit(repo, args...)
	if err != nil {
		return fmt.Errorf("%s: %w", strings.TrimSpace(errb), err)
	}
	return nil
}

func (s *IDEService) GitUnstage(repo string, paths []string) error {
	args := append([]string{"reset", "HEAD", "--"}, paths...)
	_, errb, err := runGit(repo, args...)
	if err != nil {
		return fmt.Errorf("%s: %w", strings.TrimSpace(errb), err)
	}
	return nil
}

func (s *IDEService) GitDiscard(repo string, paths []string) error {
	args := append([]string{"checkout", "--"}, paths...)
	_, errb, err := runGit(repo, args...)
	if err != nil {
		return fmt.Errorf("%s: %w", strings.TrimSpace(errb), err)
	}
	return nil
}

func (s *IDEService) GitCommit(repo, message string) (string, error) {
	out, errb, err := runGit(repo, "commit", "-m", message)
	if err != nil {
		return "", fmt.Errorf("%s: %w", strings.TrimSpace(errb), err)
	}
	return out, nil
}

func (s *IDEService) GitLog(repo string, limit int) (string, error) {
	if limit <= 0 {
		limit = 50
	}
	out, errb, err := runGit(repo, "log", fmt.Sprintf("--max-count=%d", limit), "--pretty=format:%H|%an|%ad|%s", "--date=short")
	if err != nil {
		return "", fmt.Errorf("%s: %w", strings.TrimSpace(errb), err)
	}
	return out, nil
}

func (s *IDEService) GitBranches(repo string) (string, error) {
	out, errb, err := runGit(repo, "branch", "-a", "--no-color")
	if err != nil {
		return "", fmt.Errorf("%s: %w", strings.TrimSpace(errb), err)
	}
	return out, nil
}

func (s *IDEService) GitCurrentBranch(repo string) (string, error) {
	out, errb, err := runGit(repo, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return "", fmt.Errorf("%s: %w", strings.TrimSpace(errb), err)
	}
	return strings.TrimSpace(out), nil
}

func (s *IDEService) GitCheckout(repo, branch string) error {
	_, errb, err := runGit(repo, "checkout", branch)
	if err != nil {
		return fmt.Errorf("%s: %w", strings.TrimSpace(errb), err)
	}
	return nil
}

func (s *IDEService) GitCreateBranch(repo, branch string) error {
	_, errb, err := runGit(repo, "checkout", "-b", branch)
	if err != nil {
		return fmt.Errorf("%s: %w", strings.TrimSpace(errb), err)
	}
	return nil
}

func (s *IDEService) GitDeleteBranch(repo, branch string, force bool) error {
	flag := "-d"
	if force {
		flag = "-D"
	}
	_, errb, err := runGit(repo, "branch", flag, branch)
	if err != nil {
		return fmt.Errorf("%s: %w", strings.TrimSpace(errb), err)
	}
	return nil
}

func (s *IDEService) GitFetch(repo string) error {
	_, errb, err := runGit(repo, "fetch", "--all", "--prune")
	if err != nil {
		return fmt.Errorf("%s: %w", strings.TrimSpace(errb), err)
	}
	return nil
}

func (s *IDEService) GitPull(repo string) error {
	_, errb, err := runGit(repo, "pull")
	if err != nil {
		return fmt.Errorf("%s: %w", strings.TrimSpace(errb), err)
	}
	return nil
}

func (s *IDEService) GitPush(repo string) error {
	_, errb, err := runGit(repo, "push")
	if err != nil {
		return fmt.Errorf("%s: %w", strings.TrimSpace(errb), err)
	}
	return nil
}

func (s *IDEService) GitStashList(repo string) (string, error) {
	out, errb, err := runGit(repo, "stash", "list")
	if err != nil {
		return "", fmt.Errorf("%s: %w", strings.TrimSpace(errb), err)
	}
	return out, nil
}

func (s *IDEService) GitStashSave(repo, message string) error {
	args := []string{"stash", "push"}
	if message != "" {
		args = append(args, "-m", message)
	}
	_, errb, err := runGit(repo, args...)
	if err != nil {
		return fmt.Errorf("%s: %w", strings.TrimSpace(errb), err)
	}
	return nil
}

func (s *IDEService) GitStashPop(repo string) error {
	_, errb, err := runGit(repo, "stash", "pop")
	if err != nil {
		return fmt.Errorf("%s: %w", strings.TrimSpace(errb), err)
	}
	return nil
}

func (s *IDEService) GitStashApply(repo, ref string) error {
	if ref == "" {
		ref = "stash@{0}"
	}
	_, errb, err := runGit(repo, "stash", "apply", ref)
	if err != nil {
		return fmt.Errorf("%s: %w", strings.TrimSpace(errb), err)
	}
	return nil
}

func (s *IDEService) GitStashDrop(repo, ref string) error {
	if ref == "" {
		ref = "stash@{0}"
	}
	_, errb, err := runGit(repo, "stash", "drop", ref)
	if err != nil {
		return fmt.Errorf("%s: %w", strings.TrimSpace(errb), err)
	}
	return nil
}

// GitMergeAbort aborts an in-progress merge.
func (s *IDEService) GitMergeAbort(repo string) error {
	_, errb, err := runGit(repo, "merge", "--abort")
	if err != nil {
		return fmt.Errorf("%s: %w", strings.TrimSpace(errb), err)
	}
	return nil
}

// GitRebaseContinue continues rebase.
func (s *IDEService) GitRebaseContinue(repo string) error {
	_, errb, err := runGit(repo, "rebase", "--continue")
	if err != nil {
		return fmt.Errorf("%s: %w", strings.TrimSpace(errb), err)
	}
	return nil
}

// GitRebaseAbort aborts rebase.
func (s *IDEService) GitRebaseAbort(repo string) error {
	_, errb, err := runGit(repo, "rebase", "--abort")
	if err != nil {
		return fmt.Errorf("%s: %w", strings.TrimSpace(errb), err)
	}
	return nil
}

// GitCherryPick applies a commit.
func (s *IDEService) GitCherryPick(repo, commit string) error {
	_, errb, err := runGit(repo, "cherry-pick", commit)
	if err != nil {
		return fmt.Errorf("%s: %w", strings.TrimSpace(errb), err)
	}
	return nil
}

// GitInit initializes a repo.
func (s *IDEService) GitInit(repo string) error {
	_, errb, err := runGit(repo, "init")
	if err != nil {
		return fmt.Errorf("%s: %w", strings.TrimSpace(errb), err)
	}
	return nil
}

// GitIsRepo checks if path is git repo.
func (s *IDEService) GitIsRepo(repo string) bool {
	_, _, err := runGit(repo, "rev-parse", "--is-inside-work-tree")
	return err == nil
}

// ---- Spring Boot project generation ----

func (s *IDEService) GenerateSpringBootProject(dest, name, group, artifact, javaVer, springVer string) error {
	if name == "" {
		name = "demo"
	}
	if group == "" {
		group = "com.example"
	}
	if artifact == "" {
		artifact = name
	}
	if javaVer == "" {
		javaVer = "17"
	}
	if springVer == "" {
		springVer = "3.3.5"
	}
	groupPath := strings.ReplaceAll(group, ".", string(os.PathSeparator))
	base := filepath.Join(dest, name)
	dirs := []string{
		filepath.Join(base, "src", "main", "java", groupPath),
		filepath.Join(base, "src", "main", "resources"),
		filepath.Join(base, "src", "test", "java", groupPath),
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0755); err != nil {
			return err
		}
	}
	mainClass := toPascal(name) + "Application"
	mainJava := fmt.Sprintf(`package %s;

import org.springframework.boot.SpringApplication;
import org.springframework.boot.autoconfigure.SpringBootApplication;

@SpringBootApplication
public class %s {
    public static void main(String[] args) {
        SpringApplication.run(%s.class, args);
    }
}
`, group, mainClass, mainClass)
	if err := os.WriteFile(filepath.Join(base, "src", "main", "java", groupPath, mainClass+".java"), []byte(mainJava), 0644); err != nil {
		return err
	}
	controller := fmt.Sprintf(`package %s;

import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RestController;

@RestController
public class HelloController {
    @GetMapping("/")
    public String hello() {
        return "Hello from %s!";
    }
}
`, group, name)
	if err := os.WriteFile(filepath.Join(base, "src", "main", "java", groupPath, "HelloController.java"), []byte(controller), 0644); err != nil {
		return err
	}
	pom := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>\n<project xmlns="http://maven.apache.org/POM/4.0.0"\n         xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance"\n         xsi:schemaLocation="http://maven.apache.org/POM/4.0.0 https://maven.apache.org/xsd/maven-4.0.0.xsd">\n    <modelVersion>4.0.0</modelVersion>\n    <parent>\n        <groupId>org.springframework.boot</groupId>\n        <artifactId>spring-boot-starter-parent</artifactId>\n        <version>%s</version>\n        <relativePath/>\n    </parent>\n    <groupId>%s</groupId>\n    <artifactId>%s</artifactId>\n    <version>0.0.1-SNAPSHOT</version>\n    <name>%s</name>\n    <properties>\n        <java.version>%s</java.version>\n    </properties>\n    <dependencies>\n        <dependency>\n            <groupId>org.springframework.boot</groupId>\n            <artifactId>spring-boot-starter-web</artifactId>\n        </dependency>\n        <dependency>\n            <groupId>org.springframework.boot</groupId>\n            <artifactId>spring-boot-starter-test</artifactId>\n            <scope>test</scope>\n        </dependency>\n    </dependencies>\n    <build>\n        <plugins>\n            <plugin>\n                <groupId>org.springframework.boot</groupId>\n                <artifactId>spring-boot-maven-plugin</artifactId>\n            </plugin>\n        </plugins>\n    </build>\n</project>\n`, springVer, group, artifact, name, javaVer)
	if err := os.WriteFile(filepath.Join(base, "pom.xml"), []byte(pom), 0644); err != nil {
		return err
	}
	appYml := "server:\n  port: 8080\nspring:\n  application:\n    name: " + name + "\n"
	if err := os.WriteFile(filepath.Join(base, "src", "main", "resources", "application.yml"), []byte(appYml), 0644); err != nil {
		return err
	}
	// init git
	_ = s.GitInit(base)
	return nil
}

func toPascal(s string) string {
	if s == "" {
		return "App"
	}
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == '-' || r == '_' || r == ' ' })
	var b strings.Builder
	for _, p := range parts {
		if p == "" {
			continue
		}
		runew := []rune(p)
		runew[0] = toUpper(runew[0])
		b.WriteString(string(runew))
	}
	if b.Len() == 0 {
		return "App"
	}
	return b.String()
}

func toUpper(r rune) rune {
	if r >= 'a' && r <= 'z' {
		return r - 32
	}
	return r
}

// ReadLines reads a file and returns lines (unused helper).
func (s *IDEService) ReadLines(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var lines []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1024*1024), 1024*1024)
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	return lines, sc.Err()
}

// Debug methods

// ToggleBreakpoint adds or removes a breakpoint at the given file and line.
func (s *IDEService) ToggleBreakpoint(projectPath, filePath string, line int) error {
	debugMu.Lock()
	defer debugMu.Unlock()
	if session, ok := debugSessions[projectPath]; ok {
		key := filePath + ":" + fmt.Sprintf("%d", line)
		if session.Breakpoints[key] {
			delete(session.Breakpoints, key)
		} else {
			session.Breakpoints[key] = true
		}
		return nil
	}
	return fmt.Errorf("debug session not running")
}

// GetBreakpoints returns the current breakpoints for a project.
func (s *IDEService) GetBreakpoints(projectPath string) map[string]bool {
	debugMu.Lock()
	defer debugMu.Unlock()
	if session, ok := debugSessions[projectPath]; ok {
		return session.Breakpoints
	}
	return make(map[string]bool)
}

// StartDebug starts the Java language server in debug mode for the given project root.
// It launches jdtls with JDPA debug support and pipes its stdout/stderr so the frontend
// can display the output in a dedicated panel.
func (s *IDEService) StartDebug(projectPath string) error {
	debugMu.Lock()
	defer debugMu.Unlock()
	if debugSessions == nil {
		debugSessions = make(map[string]*DebugSession)
	}
	if session, ok := debugSessions[projectPath]; ok && session.Cmd.Process != nil {
		return fmt.Errorf("debug already running for %s", projectPath)
	}
	cmd := exec.Command("jdtls", "-data", filepath.Join(projectPath, ".jdtls-data"), "-configuration", "org.eclipse.jdt.ls.core.jvmArgs=-Xrunjdwp:transport=dt_socket,address=8785,server=y,suspend=n")
	debugSessions[projectPath] = &DebugSession{
		ProjectPath: projectPath,
		Cmd:         cmd,
		Breakpoints: make(map[string]bool),
	}
	debugSessions[projectPath].Cmd = cmd
	debugRunning = true

	// Pipe stdout and stderr so we can read them later.
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		delete(debugSessions, projectPath)
		debugRunning = false
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		delete(debugSessions, projectPath)
		debugRunning = false
		return err
	}

	// Launch a goroutine to read stdout and emit events to the frontend.
	go func() {
		reader := bufio.NewReader(stdout)
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				break
			}
			// Emit debug output event to the frontend.
			if app := application.Get(); app != nil {
				_ = app.Event.Emit("debug:output", line)
			}
		}
		debugMu.Lock()
		debugRunning = false
		if s, ok := debugSessions[projectPath]; ok {
			s.Cmd = nil
			delete(debugSessions, projectPath)
		}
		debugMu.Unlock()
	}()

	// Read stderr in a similar goroutine.
	go func() {
		reader := bufio.NewReader(stderr)
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				break
			}
			// Emit debug output event to the frontend.
			if app := application.Get(); app != nil {
				_ = app.Event.Emit("debug:output", line)
			}
		}
		debugMu.Lock()
		if s, ok := debugSessions[projectPath]; ok {
			s.Cmd = nil
			delete(debugSessions, projectPath)
		}
		debugMu.Unlock()
	}()

	if err := cmd.Start(); err != nil {
		debugRunning = false
		delete(debugSessions, projectPath)
		return err
	}
	return nil
}

// StopDebug terminates the running debug session.
func (s *IDEService) StopDebug() error {
	debugMu.Lock()
	defer debugMu.Unlock()
	for _, session := range debugSessions {
		if session.Cmd != nil && session.Cmd.Process != nil {
			_ = session.Cmd.Process.Kill()
		}
		session.Cmd = nil
	}
	debugSessions = make(map[string]*DebugSession)
	debugRunning = false
	return nil
}
