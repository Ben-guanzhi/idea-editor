package main

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// jdtls runs on its own JVM, which may be newer than the JDK a project compiles
// with, so the runtime is detected (and, if missing, provisioned) separately
// from the project's toolchain. This mirrors what Zed's Java extension does:
// the editor owns the server, the user only needs a machine that can run it.
const (
	// jdtls 1.63 bundles Eclipse bundles that require osgi.ee JavaSE 25, so the
	// runtime idea-editor provisions must be 25 or newer.
	lspJavaMinMajor  = 25
	lspJREFeature    = 25
	lspServerVersion = "1.63.0"
	lspServerFile    = "jdt-language-server-1.63.0-202610191322.tar.gz"
	lspServerBaseURL = "https://download.eclipse.org/jdtls/milestones/1.63.0/"
	lspJREURLFormat  = "https://api.adoptium.net/v3/binary/latest/%d/ga/%s/%s/jre/hotspot/normal/eclipse"
	lspDownloadLimit = 30 * time.Minute
)

// ----- Locations -----

// editorDataRoot is the per-user directory idea-editor owns. It sits next to
// the local-history store so everything the app writes lives in one place.
func editorDataRoot() string {
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "idea-editor")
}

func lspToolchainRoot() string {
	return filepath.Join(editorDataRoot(), "servers")
}

func lspDownloadDir() string {
	return filepath.Join(lspToolchainRoot(), "downloads")
}

func jreInstallRoot() string {
	return filepath.Join(lspToolchainRoot(), "jre", strconv.Itoa(lspJREFeature))
}

func jdtlsInstallRoot() string {
	return filepath.Join(lspToolchainRoot(), "jdtls", lspServerVersion)
}

// lspWorkspaceDir gives every project root its own jdtls data directory. The
// path is hashed so two projects with the same base name cannot share an index,
// and the base name is kept for readability when someone opens the folder.
func lspWorkspaceDir(projectRoot string) string {
	abs, err := filepath.Abs(projectRoot)
	if err != nil || abs == "" {
		abs = projectRoot
	}
	sum := sha1.Sum([]byte(abs))
	return filepath.Join(lspToolchainRoot(), "workspaces", hex.EncodeToString(sum[:])[:16]+"-"+safeName(filepath.Base(abs)))
}

func safeName(name string) string {
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	out := b.String()
	if out == "" || out == "." || out == ".." {
		out = "workspace"
	}
	if len(out) > 48 {
		out = out[:48]
	}
	return out
}

// ----- Java runtime -----

type javaRuntime struct {
	Path    string
	Version string
	Major   int
}

var (
	javaCacheMu   sync.Mutex
	javaCached    bool
	javaCache     *javaRuntime
	javaCacheNote string
)

func javaExecutableName() string {
	if runtime.GOOS == "windows" {
		return "java.exe"
	}
	return "java"
}

var javaVersionPattern = regexp.MustCompile(`version "([^"]+)"`)

// readJavaVersion runs `java -version` once; it writes to stderr on every JDK.
func readJavaVersion(path string) (string, int) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "-version")
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	if err := cmd.Run(); err != nil && buf.Len() == 0 {
		return "", 0
	}
	match := javaVersionPattern.FindStringSubmatch(buf.String())
	if match == nil {
		return "", 0
	}
	version := match[1]
	parts := strings.Split(version, ".")
	major := 0
	if len(parts) > 0 {
		major, _ = strconv.Atoi(parts[0])
	}
	// 1.8.0_402 style versions still report as 8.
	if major == 1 && len(parts) > 1 {
		major, _ = strconv.Atoi(parts[1])
	}
	return version, major
}

// javaSearchRoots are the usual JDK manufacturer folders, checked only after
// JAVA_HOME, PATH and the provisioned runtime.
func javaSearchRoots() []string {
	switch runtime.GOOS {
	case "windows":
		programFiles := os.Getenv("ProgramFiles")
		localAppData := os.Getenv("LocalAppData")
		roots := []string{}
		for _, base := range []string{programFiles, localAppData} {
			if base == "" {
				continue
			}
			roots = append(roots,
				filepath.Join(base, "Java"),
				filepath.Join(base, "Eclipse Adoptium"),
				filepath.Join(base, "Microsoft"),
				filepath.Join(base, "Amazon Corretto"),
				filepath.Join(base, "Zulu"),
				filepath.Join(base, "Semeru"),
			)
		}
		return roots
	case "darwin":
		return []string{"/Library/Java/JavaVirtualMachines"}
	default:
		return []string{"/usr/lib/jvm", "/usr/java", "/opt/java", "/usr/local/lib/jvm"}
	}
}

func collectJavaCandidates() []string {
	var found []string
	seen := map[string]bool{}
	add := func(path string) {
		if path == "" {
			return
		}
		info, err := os.Stat(path)
		if err != nil || info.IsDir() {
			return
		}
		abs, err := filepath.Abs(path)
		if err != nil {
			abs = path
		}
		if seen[abs] {
			return
		}
		seen[abs] = true
		found = append(found, abs)
	}

	if home := os.Getenv("JAVA_HOME"); home != "" {
		add(filepath.Join(home, "bin", javaExecutableName()))
	}
	if path, err := exec.LookPath("java"); err == nil {
		add(path)
	}
	// The provisioned runtime comes before any stray JDK on disk: it is the one
	// whose version idea-editor controls.
	for _, pattern := range []string{
		filepath.Join(jreInstallRoot(), "bin", javaExecutableName()),
		filepath.Join(jreInstallRoot(), "*", "bin", javaExecutableName()),
	} {
		matches, _ := filepath.Glob(pattern)
		for _, match := range matches {
			add(match)
		}
	}
	for _, root := range javaSearchRoots() {
		patterns := []string{filepath.Join(root, "*", "bin", javaExecutableName())}
		if runtime.GOOS == "darwin" {
			patterns = append(patterns, filepath.Join(root, "*", "Contents", "Home", "bin", javaExecutableName()))
		}
		for _, pattern := range patterns {
			matches, _ := filepath.Glob(pattern)
			for _, match := range matches {
				add(match)
			}
		}
	}
	return found
}

// detectJava returns the first runtime new enough to host jdtls, plus an
// explanation when none qualifies.
func detectJava() (javaRuntime, string) {
	javaCacheMu.Lock()
	if javaCached {
		defer javaCacheMu.Unlock()
		if javaCache != nil {
			return *javaCache, ""
		}
		return javaRuntime{}, javaCacheNote
	}
	javaCacheMu.Unlock()

	var best javaRuntime
	note := ""
	for _, candidate := range collectJavaCandidates() {
		version, major := readJavaVersion(candidate)
		if major == 0 {
			continue
		}
		if best.Path == "" {
			best = javaRuntime{Path: candidate, Version: version, Major: major}
		}
		if major >= lspJavaMinMajor {
			javaCacheMu.Lock()
			javaCache = &javaRuntime{Path: candidate, Version: version, Major: major}
			javaCached = true
			javaCacheNote = ""
			javaCacheMu.Unlock()
			return *javaCache, ""
		}
		note = fmt.Sprintf("found Java %s at %s, but the language server needs Java %d or newer", version, candidate, lspJavaMinMajor)
	}
	if note == "" {
		note = fmt.Sprintf("no Java runtime found; the language server needs Java %d or newer", lspJavaMinMajor)
	}
	javaCacheMu.Lock()
	javaCached = true
	javaCache = nil
	javaCacheNote = note
	javaCacheMu.Unlock()
	return best, note
}

func invalidateJavaCache() {
	javaCacheMu.Lock()
	javaCached = false
	javaCache = nil
	javaCacheNote = ""
	javaCacheMu.Unlock()
}

// ----- jdtls distribution -----

func configDirName() string {
	switch runtime.GOOS {
	case "windows":
		return "config_win"
	case "darwin":
		return "config_mac"
	default:
		return "config_linux"
	}
}

func distLauncher(dist string) string {
	matches, _ := filepath.Glob(filepath.Join(dist, "plugins", "org.eclipse.equinox.launcher_*.jar"))
	if len(matches) == 0 {
		return ""
	}
	return matches[0]
}

// findDistRoot accepts either a distribution itself or a directory holding one
// (an extracted release archive keeps a single top-level folder).
func findDistRoot(root string) string {
	if distLauncher(root) != "" {
		return root
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		child := filepath.Join(root, entry.Name())
		if distLauncher(child) != "" {
			return child
		}
	}
	return ""
}

func serverDistCandidates() []string {
	candidates := []string{jdtlsInstallRoot()}
	for _, dir := range []string{"jdtls", "eclipse-jdtls"} {
		candidates = append(candidates, filepath.Join(os.Getenv("USERPROFILE"), dir))
		if home, err := os.UserHomeDir(); err == nil {
			candidates = append(candidates, filepath.Join(home, dir))
		}
	}
	candidates = append(candidates,
		`C:\jdtls`,
		`D:\jdtls`,
		"/usr/share/jdtls",
		"/usr/local/lib/jdtls",
		"/opt/jdtls",
	)
	candidates = append(candidates, lspToolchainRoot())
	return candidates
}

func findServerDist() string {
	for _, candidate := range serverDistCandidates() {
		if dist := findDistRoot(candidate); dist != "" {
			return dist
		}
	}
	return ""
}

// ----- Toolchain -----

type lspToolchain struct {
	Java      javaRuntime
	Dist      string
	Workspace string
}

func (tc lspToolchain) command(projectRoot string) (*exec.Cmd, error) {
	launcher := distLauncher(tc.Dist)
	if launcher == "" {
		return nil, fmt.Errorf("jdtls launcher jar missing in %s", tc.Dist)
	}
	configDir, err := ensureConfigDir(tc.Dist)
	if err != nil {
		return nil, err
	}
	if tc.Workspace == "" {
		tc.Workspace = lspWorkspaceDir(projectRoot)
	}
	if err := os.MkdirAll(tc.Workspace, 0o755); err != nil {
		return nil, err
	}
	args := []string{
		"-Declipse.application=org.eclipse.jdt.ls.core.id1",
		"-Dosgi.bundles.defaultStartLevel=4",
		"-Declipse.product=org.eclipse.jdt.ls.core.product",
		"-Dlog.level=WARN",
		"-Xmx1G",
		"--add-modules=ALL-SYSTEM",
		"--add-opens", "java.base/java.util=ALL-UNNAMED",
		"--add-opens", "java.base/java.lang=ALL-UNNAMED",
		"-jar", launcher,
		"-configuration", configDir,
		"-data", tc.Workspace,
	}
	cmd := exec.Command(tc.Java.Path, args...)
	cmd.Dir = projectRoot
	return cmd, nil
}

// lspConfigDir is a writable copy of the distribution's configuration folder:
// an installed dist may be read-only, and jdtls writes state into it.
func lspConfigDir() string {
	return filepath.Join(lspToolchainRoot(), "jdtls-config", lspServerVersion+"-"+runtime.GOOS)
}

func ensureConfigDir(dist string) (string, error) {
	dir := lspConfigDir()
	if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 {
		return dir, nil
	}
	source := filepath.Join(dist, configDirName())
	if info, err := os.Stat(source); err != nil || !info.IsDir() {
		return "", fmt.Errorf("jdtls configuration folder missing: %s", source)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, copyDir(source, dir)
}

func copyDir(source, dest string) error {
	entries, err := os.ReadDir(source)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		from := filepath.Join(source, entry.Name())
		to := filepath.Join(dest, entry.Name())
		if entry.IsDir() {
			if err := os.MkdirAll(to, 0o755); err != nil {
				return err
			}
			if err := copyDir(from, to); err != nil {
				return err
			}
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		data, err := os.ReadFile(from)
		if err != nil {
			return err
		}
		if err := os.WriteFile(to, data, info.Mode().Perm()); err != nil {
			return err
		}
	}
	return nil
}

// lspToolchainError separates what is missing from what the user can do about it.
type lspToolchainError struct {
	Need   string // "java" or "server"
	Detail string
	Hint   string
}

// inspectToolchain resolves the runtime and the server without touching the
// network. tc.Java is filled even when it is too old, so the UI can say which
// Java it found.
func inspectToolchain(projectRoot string) (lspToolchain, *lspToolchainError) {
	tc := lspToolchain{}
	java, note := detectJava()
	tc.Java = java
	if java.Path == "" || java.Major < lspJavaMinMajor {
		return tc, &lspToolchainError{
			Need:   "java",
			Detail: note,
			Hint:   fmt.Sprintf("Install OpenJDK %d or newer and set JAVA_HOME, or let idea-editor download one.", lspJavaMinMajor),
		}
	}
	dist := findServerDist()
	if dist == "" {
		return tc, &lspToolchainError{
			Need:   "server",
			Detail: "Eclipse JDT language server (jdtls) not found",
			Hint:   "Let idea-editor download jdtls, or install it and put it on PATH.",
		}
	}
	tc.Dist = dist
	if projectRoot != "" {
		tc.Workspace = lspWorkspaceDir(projectRoot)
	}
	return tc, nil
}

// ----- Provisioning -----

var (
	toolchainMu          sync.Mutex
	toolchainDownloading bool
)

func toolchainDownloadSupported() bool {
	switch runtime.GOOS {
	case "windows", "linux", "darwin":
		return runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64"
	}
	return false
}

func adoptiumPlatform() (string, string) {
	osName := ""
	switch runtime.GOOS {
	case "windows":
		osName = "windows"
	case "darwin":
		osName = "mac"
	case "linux":
		osName = "linux"
	}
	arch := ""
	switch runtime.GOARCH {
	case "amd64":
		arch = "x64"
	case "arm64":
		arch = "aarch64"
	}
	return osName, arch
}

func lspJREURL() string {
	osName, arch := adoptiumPlatform()
	return fmt.Sprintf(lspJREURLFormat, lspJREFeature, osName, arch)
}

func lspServerURL() string {
	return lspServerBaseURL + lspServerFile
}

// ensureToolchain resolves the runtime and the server, downloading whichever is
// missing into the app data directory. It is serialised so two entry points
// (auto-start and the status-bar button) cannot download the same archive twice.
func ensureToolchain(projectRoot string) (lspToolchain, *lspToolchainError) {
	toolchainMu.Lock()
	defer toolchainMu.Unlock()

	tc, problem := inspectToolchain(projectRoot)
	if problem == nil {
		return tc, nil
	}
	if !toolchainDownloadSupported() {
		problem.Hint = fmt.Sprintf("Automatic setup is not available on %s/%s. %s", runtime.GOOS, runtime.GOARCH, problem.Hint)
		return tc, problem
	}

	// Every download goes through here, so the starting/provisioning state that
	// the status bar renders is set once, in one place.
	setToolchainDownloading(true)
	defer setToolchainDownloading(false)
	emitLSPStatus(currentLSPStatus())

	if problem.Need == "java" {
		if err := provisionJRE(); err != nil {
			return tc, &lspToolchainError{
				Need:   "java",
				Detail: "downloading Java failed: " + err.Error(),
				Hint:   fmt.Sprintf("Check the network connection and retry, or install OpenJDK %d+ and set JAVA_HOME.", lspJavaMinMajor),
			}
		}
		invalidateJavaCache()
	}
	if findServerDist() == "" {
		if err := provisionJDTLS(); err != nil {
			return tc, &lspToolchainError{
				Need:   "server",
				Detail: "downloading jdtls failed: " + err.Error(),
				Hint:   "Check the network connection and retry the download.",
			}
		}
	}
	if tc, problem = inspectToolchain(projectRoot); problem != nil {
		return tc, problem
	}
	return tc, nil
}

func provisionJRE() error {
	emitLSPProgress("Java", fmt.Sprintf("downloading Java %d runtime", lspJREFeature), 0)
	archive := filepath.Join(lspDownloadDir(), fmt.Sprintf("jre-%d.zip", lspJREFeature))
	if err := downloadFile(lspJREURL(), archive, fmt.Sprintf("Java %d runtime", lspJREFeature)); err != nil {
		return err
	}
	defer os.Remove(archive)
	dest := jreInstallRoot()
	if err := installArchive(archive, dest); err != nil {
		return err
	}
	if findJavaHome(dest) == "" {
		return fmt.Errorf("downloaded archive did not contain a Java runtime")
	}
	return nil
}

func provisionJDTLS() error {
	emitLSPProgress("Java", "downloading jdtls "+lspServerVersion, 0)
	archive := filepath.Join(lspDownloadDir(), lspServerFile)
	if err := downloadFile(lspServerURL(), archive, "jdtls "+lspServerVersion); err != nil {
		return err
	}
	defer os.Remove(archive)
	return installArchive(archive, jdtlsInstallRoot())
}

// installArchive unpacks next to the destination and only then moves it into
// place, so an interrupted run cannot leave a half-installed runtime that looks
// usable to detection.
func installArchive(archive, dest string) error {
	staging := dest + ".partial"
	if err := os.RemoveAll(staging); err != nil {
		return err
	}
	if err := os.MkdirAll(staging, 0o755); err != nil {
		return err
	}
	if err := extractArchive(archive, staging); err != nil {
		os.RemoveAll(staging)
		return err
	}
	if err := os.RemoveAll(dest); err != nil {
		os.RemoveAll(staging)
		return err
	}
	if err := os.Rename(staging, dest); err != nil {
		os.RemoveAll(staging)
		return err
	}
	return nil
}

func findJavaHome(root string) string {
	exe := javaExecutableName()
	check := func(dir string) bool {
		info, err := os.Stat(filepath.Join(dir, "bin", exe))
		return err == nil && !info.IsDir()
	}
	if check(root) {
		return root
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		child := filepath.Join(root, entry.Name())
		if check(child) {
			return child
		}
	}
	return ""
}

// ----- Download and extract -----

var (
	progressMu      sync.Mutex
	progressLastAt  time.Time
	progressLastPct int
)

// emitDownloadProgress throttles to one update per 2 seconds (or 1%) so a 40 MB
// archive does not flood the event channel.
func emitDownloadProgress(label string, written, total int64) {
	percent := 0
	if total > 0 {
		percent = int(written * 100 / total)
	}
	progressMu.Lock()
	now := time.Now()
	if percent == progressLastPct && now.Sub(progressLastAt) < 2*time.Second {
		progressMu.Unlock()
		return
	}
	progressLastAt = now
	progressLastPct = percent
	progressMu.Unlock()

	message := fmt.Sprintf("downloading %s (%.0f MB)", label, float64(written)/1e6)
	if total > 0 {
		message = fmt.Sprintf("downloading %s %d%%", label, percent)
	}
	emitLSPProgress("Java", message, percent)
}

// downloadAttempts covers the flaky-network case: a stalled transfer is aborted
// by the idle watchdog and picked up again from its partial file.
const (
	downloadAttempts   = 4
	downloadIdleWindow = 90 * time.Second
)

var downloadHTTPClient = &http.Client{
	Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		TLSHandshakeTimeout:   30 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second,
		ExpectContinueTimeout: 5 * time.Second,
	},
}

func downloadFile(url, dest, label string) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	partial := dest + ".part"
	var lastErr error
	for attempt := 1; attempt <= downloadAttempts; attempt++ {
		if attempt > 1 {
			emitLSPProgress("Java", fmt.Sprintf("retrying %s (%d/%d)", label, attempt, downloadAttempts), 0)
			time.Sleep(time.Duration(attempt-1) * 3 * time.Second)
		}
		if err := downloadAttempt(url, partial, label); err != nil {
			lastErr = err
			continue
		}
		return os.Rename(partial, dest)
	}
	return lastErr
}

// downloadAttempt transfers the remaining bytes into partial, resuming from what
// an earlier attempt already wrote.
func downloadAttempt(url, partial, label string) error {
	ctx, cancel := context.WithTimeout(context.Background(), lspDownloadLimit)
	defer cancel()

	offset := int64(0)
	if info, err := os.Stat(partial); err == nil {
		offset = info.Size()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "idea-editor/"+lspServerVersion)
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	resp, err := downloadHTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusPartialContent:
		// Resumed as asked.
	case http.StatusOK:
		offset = 0
	case http.StatusRequestedRangeNotSatisfiable:
		// The partial file matches (or exceeds) the archive: start over.
		_ = os.Remove(partial)
		return fmt.Errorf("partial download rejected by the server, restarting")
	default:
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("HTTP %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}

	flags := os.O_CREATE | os.O_WRONLY
	if offset > 0 {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
	}
	file, err := os.OpenFile(partial, flags, 0o644)
	if err != nil {
		return err
	}

	total := resp.ContentLength
	if total > 0 {
		total += offset
	}

	// A silent connection would otherwise sit until the overall timeout; the
	// watchdog cancels an attempt that makes no progress.
	lastActivity := time.Now()
	var activityMu sync.Mutex
	done := make(chan struct{})
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				activityMu.Lock()
				idle := time.Since(lastActivity)
				activityMu.Unlock()
				if idle > downloadIdleWindow {
					cancel()
					return
				}
			}
		}
	}()
	defer close(done)

	written := offset
	buf := make([]byte, 256*1024)
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, writeErr := file.Write(buf[:n]); writeErr != nil {
				file.Close()
				return writeErr
			}
			written += int64(n)
			activityMu.Lock()
			lastActivity = time.Now()
			activityMu.Unlock()
			emitDownloadProgress(label, written, total)
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			file.Close()
			return readErr
		}
	}
	return file.Close()
}

func extractArchive(archive, dest string) error {
	file, err := os.Open(archive)
	if err != nil {
		return err
	}
	head := make([]byte, 4)
	n, _ := io.ReadFull(file, head)
	_, _ = file.Seek(0, io.SeekStart)
	file.Close()

	switch {
	case n >= 2 && head[0] == 0x1f && head[1] == 0x8b:
		return extractTarGz(archive, dest)
	case n >= 4 && head[0] == 'P' && head[1] == 'K':
		return extractZip(archive, dest)
	default:
		return fmt.Errorf("unsupported archive format: %s", filepath.Base(archive))
	}
}

func archiveTarget(dest, name string) (string, error) {
	clean := filepath.Clean(filepath.FromSlash(strings.TrimPrefix(name, "./")))
	if clean == "." || clean == ".." || filepath.IsAbs(clean) {
		return "", fmt.Errorf("refusing archive entry %q", name)
	}
	target := filepath.Join(dest, clean)
	base := filepath.Clean(dest) + string(os.PathSeparator)
	if !strings.HasPrefix(target, base) {
		return "", fmt.Errorf("archive entry %q escapes the install directory", name)
	}
	return target, nil
}

func extractTarGz(archive, dest string) error {
	file, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer file.Close()
	gz, err := gzip.NewReader(bufio.NewReaderSize(file, 1<<20))
	if err != nil {
		return err
	}
	defer gz.Close()

	reader := tar.NewReader(gz)
	for {
		header, err := reader.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		target, err := archiveTarget(dest, header.Name)
		if err != nil {
			return err
		}
		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(header.Mode).Perm()
			if mode == 0 {
				mode = 0o644
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, reader); err != nil {
				out.Close()
				return err
			}
			if err := out.Close(); err != nil {
				return err
			}
		}
	}
}

func extractZip(archive, dest string) error {
	reader, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer reader.Close()
	for _, entry := range reader.File {
		target, err := archiveTarget(dest, entry.Name)
		if err != nil {
			return err
		}
		if entry.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		source, err := entry.Open()
		if err != nil {
			return err
		}
		mode := entry.Mode().Perm()
		if mode == 0 {
			mode = 0o644
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
		if err != nil {
			source.Close()
			return err
		}
		if _, err := io.Copy(out, source); err != nil {
			out.Close()
			source.Close()
			return err
		}
		source.Close()
		if err := out.Close(); err != nil {
			return err
		}
	}
	return nil
}

func setToolchainDownloading(busy bool) {
	lspInfoMu.Lock()
	toolchainDownloading = busy
	lspInfoMu.Unlock()
}
