package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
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

const (
	defaultLatestReleaseURL = "https://api.github.com/repos/Miruko2/eleme-agent/releases/latest"
	defaultReleasesPageURL  = "https://github.com/Miruko2/eleme-agent/releases"
	updateDisabledEnv       = "ELEME_AGENT_NO_UPDATE_CHECK"
	updateFlagWaitPID       = "--wait-pid="
	updateAssetName         = "eleme-agent.exe"
	updateChecksumAsset     = "SHA256SUMS.txt"

	maxUpdateBinaryBytes = 100 << 20 // 100 MiB safety cap
	maxChecksumBytes     = 64 << 10  // 64 KiB safety cap
)

// UpdateStatus is sent to the desktop dashboard so the topbar can show a gentle
// update prompt and live download/verification progress.
type UpdateStatus struct {
	State          string `json:"state"` // idle, checking, up_to_date, available, downloading, verifying, applying, restarting, error
	CurrentVersion string `json:"current_version"`
	LatestVersion  string `json:"latest_version,omitempty"`
	ReleaseURL     string `json:"release_url,omitempty"`
	Notes          string `json:"notes,omitempty"`
	Available      bool   `json:"available"`
	CanAutoApply   bool   `json:"can_auto_apply"`
	Progress       int    `json:"progress,omitempty"`
	Downloaded     int64  `json:"downloaded,omitempty"`
	Total          int64  `json:"total,omitempty"`
	Error          string `json:"error,omitempty"`
	Manual         bool   `json:"manual,omitempty"`
}

type githubRelease struct {
	TagName    string               `json:"tag_name"`
	Name       string               `json:"name"`
	HTMLURL    string               `json:"html_url"`
	Body       string               `json:"body"`
	Draft      bool                 `json:"draft"`
	Prerelease bool                 `json:"prerelease"`
	Assets     []githubReleaseAsset `json:"assets"`
}

type githubReleaseAsset struct {
	Name               string `json:"name"`
	Size               int64  `json:"size"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type appUpdater struct {
	mu              sync.Mutex
	currentVersion  string
	apiURL          string
	releasesPageURL string
	assetName       string
	goos            string
	allowTestHosts  bool

	exePath  func() (string, error)
	relaunch func(exe string, args []string) error
	onStatus func(UpdateStatus)

	state          UpdateStatus
	downloadURL    string
	expectedSHA256 string
	applying       bool
}

func newAppUpdater(currentVersion string, onStatus func(UpdateStatus)) *appUpdater {
	return &appUpdater{
		currentVersion:  normalizeVersionTag(currentVersion),
		apiURL:          defaultLatestReleaseURL,
		releasesPageURL: defaultReleasesPageURL,
		assetName:       updateAssetName,
		goos:            runtime.GOOS,
		exePath:         resolvedExecutablePath,
		relaunch:        startRelaunchedProcess,
		onStatus:        onStatus,
		state: UpdateStatus{
			State:          "idle",
			CurrentVersion: normalizeVersionTag(currentVersion),
			ReleaseURL:     defaultReleasesPageURL,
		},
	}
}

func resolvedExecutablePath() (string, error) {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return "", errors.New("无法定位当前程序路径")
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil && resolved != "" {
		return resolved, nil
	}
	return exe, nil
}

func startRelaunchedProcess(exe string, args []string) error {
	cmd := exec.Command(exe, args...)
	cmd.Stdin = nil
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	return cmd.Start()
}

func parseWaitPIDFlag(args []string) int {
	for _, arg := range args {
		if raw, ok := strings.CutPrefix(arg, updateFlagWaitPID); ok {
			pid, err := strconv.Atoi(strings.TrimSpace(raw))
			if err == nil && pid > 0 {
				return pid
			}
		}
	}
	return 0
}

// cleanupOldExecutables removes backup and temporary files left behind by an
// earlier in-place update. Locked files (e.g. held by a still-running --mcp
// process) are skipped silently and cleaned up on a later launch.
func cleanupOldExecutables(exe string) {
	if exe == "" {
		var err error
		exe, err = resolvedExecutablePath()
		if err != nil {
			return
		}
	}
	dir := filepath.Dir(exe)
	base := filepath.Base(exe)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	oldPrefix := base + ".old"
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if name == oldPrefix || strings.HasPrefix(name, oldPrefix+".") ||
			(strings.HasPrefix(name, ".eleme-agent-update-") && strings.HasSuffix(name, ".tmp")) {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

func normalizeVersionTag(v string) string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(strings.TrimPrefix(v, "v"), "V")
	if v == "" {
		return ""
	}
	return "v" + v
}

func parseSemver(v string) ([3]int, bool) {
	var out [3]int
	s := strings.TrimSpace(v)
	s = strings.TrimPrefix(strings.TrimPrefix(s, "v"), "V")
	if s == "" || strings.ContainsAny(s, "-+") {
		return out, false
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, part := range parts {
		if part == "" {
			return out, false
		}
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

func compareSemver(a, b string) (int, bool) {
	va, okA := parseSemver(a)
	vb, okB := parseSemver(b)
	if !okA || !okB {
		return 0, false
	}
	for i := 0; i < 3; i++ {
		if va[i] > vb[i] {
			return 1, true
		}
		if va[i] < vb[i] {
			return -1, true
		}
	}
	return 0, true
}

func isAllowedUpdateURL(raw string, allowTestHosts bool) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	scheme := strings.ToLower(parsed.Scheme)
	host := strings.ToLower(parsed.Hostname())
	if allowTestHosts && (host == "127.0.0.1" || host == "localhost") && (scheme == "http" || scheme == "https") {
		return true
	}
	if scheme != "https" {
		return false
	}
	switch host {
	case "github.com",
		"api.github.com",
		"release-assets.githubusercontent.com",
		"objects.githubusercontent.com",
		"github-releases.githubusercontent.com",
		"raw.githubusercontent.com":
		return true
	default:
		return false
	}
}

func isAllowedReleasePageURL(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	return strings.EqualFold(parsed.Scheme, "https") &&
		strings.EqualFold(parsed.Hostname(), "github.com") &&
		strings.HasPrefix(parsed.Path, "/Miruko2/eleme-agent/releases")
}

var (
	sha256LineRE   = regexp.MustCompile(`(?i)^\s*([a-f0-9]{64})(?:\s+\*?(.+?))?\s*$`)
	sha256InlineRE = regexp.MustCompile(`(?i)sha-?256[^\r\n]{0,32}?([a-f0-9]{64})`)
)

// parseSHA256ForAsset extracts the expected 64-char hex SHA-256 digest for the
// target binary from either a SHA256SUMS.txt file or GitHub release notes.
func parseSHA256ForAsset(text, assetName string) string {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var bareMatch string
	nonEmpty := 0
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		nonEmpty++
		if m := sha256LineRE.FindStringSubmatch(trimmed); m != nil {
			digest := strings.ToLower(m[1])
			file := strings.TrimSpace(m[2])
			if file != "" {
				if strings.EqualFold(filepath.Base(file), assetName) {
					return digest
				}
			} else if bareMatch == "" {
				bareMatch = digest
			}
		}
	}
	if nonEmpty == 1 && bareMatch != "" {
		return bareMatch
	}
	// Fallback: parse markdown release notes lines referencing the asset or SHA-256.
	var fallback string
	for _, line := range lines {
		m := sha256InlineRE.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		digest := strings.ToLower(m[1])
		if strings.Contains(strings.ToLower(line), strings.ToLower(assetName)) {
			return digest
		}
		if fallback == "" {
			fallback = digest
		}
	}
	return fallback
}

func summarizeReleaseNotes(body string) string {
	var out []string
	for _, raw := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.Contains(line, "SHA-256") || strings.Contains(line, "PolyForm") {
			continue
		}
		line = strings.TrimLeft(line, "-*• ")
		line = strings.ReplaceAll(line, "**", "")
		line = strings.ReplaceAll(line, "`", "")
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		out = append(out, line)
		if len(out) >= 3 {
			break
		}
	}
	return truncateRunes(strings.Join(out, "\n"), 220)
}

func (u *appUpdater) httpClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 6 {
				return errors.New("下载重定向次数过多")
			}
			if !isAllowedUpdateURL(req.URL.String(), u.allowTestHosts) {
				return errors.New("已拦截非官方域名重定向")
			}
			return nil
		},
	}
}

func (u *appUpdater) Status() UpdateStatus {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.state
}

func (u *appUpdater) setStatus(status UpdateStatus) UpdateStatus {
	u.mu.Lock()
	u.state = status
	cb := u.onStatus
	u.mu.Unlock()
	if cb != nil {
		cb(status)
	}
	return status
}

func (u *appUpdater) Check(ctx context.Context, manual bool) (UpdateStatus, error) {
	if !manual && envTruthy(os.Getenv(updateDisabledEnv)) {
		return u.Status(), nil
	}

	u.mu.Lock()
	if u.applying {
		cur := u.state
		u.mu.Unlock()
		return cur, nil
	}
	current := u.currentVersion
	apiURL := u.apiURL
	releasesPage := u.releasesPageURL
	assetName := u.assetName
	goos := u.goos
	u.mu.Unlock()

	if manual {
		u.setStatus(UpdateStatus{
			State:          "checking",
			CurrentVersion: current,
			ReleaseURL:     releasesPage,
			Manual:         true,
		})
	}

	if !isAllowedUpdateURL(apiURL, u.allowTestHosts) {
		return u.failCheck(current, releasesPage, manual, errors.New("更新地址不在官方允许范围内"))
	}

	timeout := 8 * time.Second
	if manual {
		timeout = 12 * time.Second
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, apiURL, nil)
	if err != nil {
		return u.failCheck(current, releasesPage, manual, err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "eleme-agent/"+strings.TrimPrefix(current, "v"))

	resp, err := u.httpClient(timeout).Do(req)
	if err != nil {
		return u.failCheck(current, releasesPage, manual, errors.New("暂时无法连接到 GitHub 检查更新"))
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return u.failCheck(current, releasesPage, manual, fmt.Errorf("检查更新返回状态 %d", resp.StatusCode))
	}

	var rel githubRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 512<<10)).Decode(&rel); err != nil {
		return u.failCheck(current, releasesPage, manual, errors.New("解析更新信息失败"))
	}

	releaseURL := releasesPage
	if isAllowedUpdateURL(rel.HTMLURL, u.allowTestHosts) {
		releaseURL = rel.HTMLURL
	}
	latest := normalizeVersionTag(rel.TagName)
	cmp, ok := compareSemver(latest, current)
	if rel.Draft || rel.Prerelease || !ok || cmp <= 0 {
		state := "idle"
		if manual {
			state = "up_to_date"
		}
		u.mu.Lock()
		u.downloadURL, u.expectedSHA256 = "", ""
		u.mu.Unlock()
		return u.setStatus(UpdateStatus{
			State:          state,
			CurrentVersion: current,
			LatestVersion:  latest,
			ReleaseURL:     releaseURL,
			Available:      false,
			Manual:         manual,
		}), nil
	}

	var downloadURL, checksumURL string
	for _, asset := range rel.Assets {
		switch {
		case strings.EqualFold(asset.Name, assetName):
			if isAllowedUpdateURL(asset.BrowserDownloadURL, u.allowTestHosts) {
				downloadURL = asset.BrowserDownloadURL
			}
		case strings.EqualFold(asset.Name, updateChecksumAsset) || strings.EqualFold(asset.Name, assetName+".sha256"):
			if isAllowedUpdateURL(asset.BrowserDownloadURL, u.allowTestHosts) {
				checksumURL = asset.BrowserDownloadURL
			}
		}
	}

	expectedSHA := ""
	if checksumURL != "" {
		if body, err := u.fetchSmallText(reqCtx, checksumURL, 8*time.Second); err == nil {
			expectedSHA = parseSHA256ForAsset(body, assetName)
		}
	}
	if expectedSHA == "" {
		expectedSHA = parseSHA256ForAsset(rel.Body, assetName)
	}

	u.mu.Lock()
	u.downloadURL = downloadURL
	u.expectedSHA256 = expectedSHA
	u.mu.Unlock()

	canAuto := goos == "windows" && downloadURL != "" && len(expectedSHA) == 64
	return u.setStatus(UpdateStatus{
		State:          "available",
		CurrentVersion: current,
		LatestVersion:  latest,
		ReleaseURL:     releaseURL,
		Notes:          summarizeReleaseNotes(rel.Body),
		Available:      true,
		CanAutoApply:   canAuto,
		Manual:         manual,
	}), nil
}

func (u *appUpdater) failCheck(current, releaseURL string, manual bool, err error) (UpdateStatus, error) {
	if !manual {
		// Background checks must fail silently so offline users are never bothered.
		return u.Status(), err
	}
	return u.setStatus(UpdateStatus{
		State:          "error",
		CurrentVersion: current,
		ReleaseURL:     releaseURL,
		Error:          err.Error(),
		Manual:         true,
	}), err
}

func (u *appUpdater) fetchSmallText(ctx context.Context, rawURL string, timeout time.Duration) (string, error) {
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "eleme-agent/"+strings.TrimPrefix(u.currentVersion, "v"))
	resp, err := u.httpClient(timeout).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxChecksumBytes))
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// Apply downloads the latest release binary, verifies its SHA-256 checksum,
// atomically swaps it into place, and spawns the new binary with --wait-pid.
func (u *appUpdater) Apply(ctx context.Context, relaunchArgs []string) (UpdateStatus, error) {
	u.mu.Lock()
	if u.applying {
		cur := u.state
		u.mu.Unlock()
		return cur, nil
	}
	needCheck := !u.state.Available || u.downloadURL == "" || u.expectedSHA256 == ""
	u.mu.Unlock()

	if needCheck {
		status, err := u.Check(ctx, true)
		if err != nil || !status.Available {
			return status, err
		}
	}

	u.mu.Lock()
	if u.applying {
		cur := u.state
		u.mu.Unlock()
		return cur, nil
	}
	base := u.state
	downloadURL := u.downloadURL
	expectedSHA := u.expectedSHA256
	goos := u.goos
	exeFn := u.exePath
	relaunchFn := u.relaunch
	if !base.Available || !base.CanAutoApply || downloadURL == "" || len(expectedSHA) != 64 {
		u.mu.Unlock()
		return u.failApply(base, errors.New("当前版本缺少 SHA-256 校验或不支持一键替换，请打开发布页手动下载"))
	}
	u.applying = true
	u.mu.Unlock()

	defer func() {
		u.mu.Lock()
		u.applying = false
		u.mu.Unlock()
	}()

	exePath, err := exeFn()
	if err != nil {
		return u.failApply(base, err)
	}
	dir := filepath.Dir(exePath)

	tmpFile, err := os.CreateTemp(dir, ".eleme-agent-update-*.tmp")
	if err != nil {
		return u.failApply(base, errors.New("当前程序目录没有写入权限，请打开发布页手动下载替换"))
	}
	tmpPath := tmpFile.Name()
	keepTmp := false
	defer func() {
		if tmpFile != nil {
			_ = tmpFile.Close()
		}
		if !keepTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	if !isAllowedUpdateURL(downloadURL, u.allowTestHosts) {
		return u.failApply(base, errors.New("下载地址不在官方允许范围内"))
	}

	downloading := base
	downloading.State = "downloading"
	downloading.Progress = 0
	downloading.Error = ""
	u.setStatus(downloading)

	dlCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(dlCtx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return u.failApply(base, err)
	}
	req.Header.Set("User-Agent", "eleme-agent/"+strings.TrimPrefix(base.CurrentVersion, "v"))

	resp, err := u.httpClient(2 * time.Minute).Do(req)
	if err != nil {
		return u.failApply(base, errors.New("下载更新失败，请检查网络或打开发布页手动下载"))
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return u.failApply(base, fmt.Errorf("下载更新返回状态 %d", resp.StatusCode))
	}

	total := resp.ContentLength
	hasher := sha256.New()
	var written int64
	var header [2]byte
	buf := make([]byte, 32*1024)
	lastEmit := time.Now()
	limited := io.LimitReader(resp.Body, maxUpdateBinaryBytes+1)

	for {
		n, readErr := limited.Read(buf)
		if n > 0 {
			if written < 2 {
				for i := 0; i < n && int(written)+i < 2; i++ {
					header[int(written)+i] = buf[i]
				}
			}
			written += int64(n)
			if written > maxUpdateBinaryBytes {
				return u.failApply(base, errors.New("下载文件体积异常，已取消更新"))
			}
			if _, wErr := tmpFile.Write(buf[:n]); wErr != nil {
				return u.failApply(base, errors.New("写入更新文件失败，请检查磁盘空间"))
			}
			_, _ = hasher.Write(buf[:n])

			if time.Since(lastEmit) >= 120*time.Millisecond {
				lastEmit = time.Now()
				p := 0
				if total > 0 {
					p = int(min(99, written*100/total))
				}
				downloading.Progress = p
				downloading.Downloaded = written
				downloading.Total = total
				u.setStatus(downloading)
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return u.failApply(base, errors.New("下载中断，请重试或打开发布页手动下载"))
		}
	}

	if err := tmpFile.Close(); err != nil {
		tmpFile = nil
		return u.failApply(base, errors.New("保存更新文件失败"))
	}
	tmpFile = nil

	verifying := base
	verifying.State = "verifying"
	verifying.Progress = 100
	verifying.Downloaded = written
	verifying.Total = max(total, written)
	u.setStatus(verifying)

	if written == 0 || (goos == "windows" && (header[0] != 'M' || header[1] != 'Z')) {
		return u.failApply(base, errors.New("下载的文件不是有效的 Windows 程序，已取消更新"))
	}
	actualSHA := hex.EncodeToString(hasher.Sum(nil))
	if !strings.EqualFold(actualSHA, expectedSHA) {
		return u.failApply(base, errors.New("SHA-256 校验未通过，已放弃本次更新以保障安全"))
	}
	_ = os.Chmod(tmpPath, 0o755)

	applying := verifying
	applying.State = "applying"
	u.setStatus(applying)

	backupPath := exePath + ".old"
	if err := os.Remove(backupPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		// An earlier MCP process may still hold the .old handle; pick a fresh name.
		backupPath = fmt.Sprintf("%s.old.%d", exePath, time.Now().UnixNano())
	}

	if err := os.Rename(exePath, backupPath); err != nil {
		return u.failApply(base, errors.New("无法替换当前程序文件，请打开发布页手动更新"))
	}
	if err := os.Rename(tmpPath, exePath); err != nil {
		_ = os.Rename(backupPath, exePath) // roll back
		return u.failApply(base, errors.New("写入新版本失败，已恢复原程序"))
	}
	keepTmp = true

	restarting := applying
	restarting.State = "restarting"
	u.setStatus(restarting)

	args := append([]string{fmt.Sprintf("%s%d", updateFlagWaitPID, os.Getpid())}, relaunchArgs...)
	if err := relaunchFn(exePath, args); err != nil {
		restarting.State = "error"
		restarting.Error = "新版本已替换完成，但自动重启失败，请手动重新打开程序"
		return u.setStatus(restarting), err
	}
	return restarting, nil
}

func (u *appUpdater) failApply(base UpdateStatus, err error) (UpdateStatus, error) {
	failed := base
	failed.State = "error"
	failed.Progress = 0
	failed.Error = err.Error()
	failed.Manual = true
	return u.setStatus(failed), err
}
