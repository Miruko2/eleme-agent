package main

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	dashboardFlagFromMCP   = "--from-mcp"
	dashboardFlagAutoTrack = "--auto-track"
	dashboardFlagFocus     = "--focus"
	dashboardFlagIsland    = "--island"
	dashboardFlagDashboard = "--dashboard"
	dashboardFlagPayment   = "--payment"
	dashboardFlagAlert     = "--alert-distance="
	dashboardUniqueID      = "com.eleme-agent.dashboard.v1"
	dashboardDisabledEnv   = "ELEME_AGENT_NO_DASHBOARD"

	windowModeDashboard      = "dashboard"
	windowModeIsland         = "island"
	windowModeIslandExpanded = "island-expanded"
)

func envTruthy(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func parseDashboardFlags(args []string) (fromMCP, autoTrack, focus bool, modeOverride string) {
	fromMCP = slices.Contains(args, dashboardFlagFromMCP)
	autoTrack = slices.Contains(args, dashboardFlagAutoTrack)
	focus = slices.Contains(args, dashboardFlagFocus)
	if slices.Contains(args, dashboardFlagIsland) {
		modeOverride = windowModeIsland
	} else if slices.Contains(args, dashboardFlagDashboard) {
		modeOverride = windowModeDashboard
	}
	return fromMCP, autoTrack, focus, modeOverride
}

func parseAlertDistanceFlag(args []string) (int, bool) {
	for _, arg := range args {
		if !strings.HasPrefix(arg, dashboardFlagAlert) {
			continue
		}
		metres, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(arg, dashboardFlagAlert)))
		if err == nil && metres >= 0 && metres <= 5000 {
			return metres, true
		}
	}
	return 0, false
}

// dashboardLauncher spawns the desktop dashboard on demand when an MCP agent
// begins ordering or tracking. Wails's SingleInstanceLock guarantees that at
// most one desktop window ever exists; when one is already open, the spawned
// helper forwards its flags to the running window and exits immediately.
type dashboardLauncher struct {
	mu          sync.Mutex
	disabled    bool
	startedOnce bool
	lastLaunch  time.Time
	lastTrack   bool
	cooldown    time.Duration
	now         func() time.Time
	start       func(args []string) error
}

func newDashboardLauncher(disabled bool) *dashboardLauncher {
	return &dashboardLauncher{
		disabled: disabled || envTruthy(os.Getenv(dashboardDisabledEnv)),
		cooldown: 3 * time.Second,
		now:      time.Now,
		start:    startDashboardProcess,
	}
}

func startDashboardProcess(args []string) error {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return errors.New("无法定位当前 eleme-agent 可执行文件")
	}
	cmd := exec.Command(exe, args...)
	// Keep stdio detached from the MCP JSON-RPC pipes.
	cmd.Stdin = nil
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// Ensure launches (or notifies) the single-instance desktop dashboard for
// explicit ordering / order-list actions. Rapid calls within cooldown are
// coalesced unless autoTrack is being upgraded from false to true.
func (d *dashboardLauncher) Ensure(autoTrack bool) bool {
	if d == nil {
		return false
	}
	d.mu.Lock()
	if d.disabled {
		d.mu.Unlock()
		return false
	}
	now := d.now()
	if !d.lastLaunch.IsZero() && now.Sub(d.lastLaunch) < d.cooldown && (!autoTrack || d.lastTrack) {
		d.mu.Unlock()
		return false
	}
	d.startedOnce = true
	d.lastLaunch = now
	d.lastTrack = autoTrack
	start := d.start
	d.mu.Unlock()

	args := []string{dashboardFlagFromMCP}
	if autoTrack {
		args = append(args, dashboardFlagAutoTrack)
	}
	_ = start(args)
	return true
}

// EnsureOnce launches the desktop dashboard at most once per MCP session, so
// background polling or repeated status reads never reopen a window the user
// explicitly closed.
func (d *dashboardLauncher) EnsureOnce(autoTrack bool) bool {
	if d == nil {
		return false
	}
	d.mu.Lock()
	if d.disabled || d.startedOnce {
		d.mu.Unlock()
		return false
	}
	d.startedOnce = true
	d.lastLaunch = d.now()
	d.lastTrack = autoTrack
	start := d.start
	d.mu.Unlock()

	args := []string{dashboardFlagFromMCP}
	if autoTrack {
		args = append(args, dashboardFlagAutoTrack)
	}
	_ = start(args)
	return true
}

// Show explicitly opens the desktop dashboard or brings the existing window to
// the foreground, optionally switching between "island" and "dashboard" mode.
func (d *dashboardLauncher) Show(autoTrack bool, mode string) error {
	return d.show(autoTrack, mode, nil)
}

func (d *dashboardLauncher) ShowWithAlert(autoTrack bool, mode string, metres int) error {
	if metres < 0 || metres > 5000 {
		return &ActionError{Code: "invalid_alert_distance", Message: "提醒距离应在 0 到 5000 米之间。"}
	}
	return d.show(autoTrack, mode, &metres)
}

// AskPayment tells the desktop window that the user has to pay now. It does not
// take the focus: the browser window is the one to look at.
func (d *dashboardLauncher) AskPayment() error {
	if d == nil {
		return errors.New("桌面看板启动器未初始化")
	}
	d.mu.Lock()
	if d.disabled {
		d.mu.Unlock()
		return errDashboardDisabled()
	}
	d.startedOnce = true
	d.lastLaunch, d.lastTrack = d.now(), true
	start := d.start
	d.mu.Unlock()
	return start([]string{dashboardFlagFromMCP, dashboardFlagAutoTrack, dashboardFlagPayment})
}

func errDashboardDisabled() error {
	return &ActionError{Code: "dashboard_disabled", Message: "当前 MCP 进程已通过 --no-dashboard 或 ELEME_AGENT_NO_DASHBOARD 禁用自动打开桌面看板。"}
}

func (d *dashboardLauncher) show(autoTrack bool, mode string, alertDistance *int) error {
	if d == nil {
		return errors.New("桌面看板启动器未初始化")
	}
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode != "" && mode != windowModeDashboard && mode != windowModeIsland {
		return &ActionError{Code: "invalid_mode", Message: "mode 仅支持 island（悬浮灵动岛）或 dashboard（完整看板）。"}
	}
	d.mu.Lock()
	if d.disabled {
		d.mu.Unlock()
		return errDashboardDisabled()
	}
	d.startedOnce = true
	d.lastLaunch = d.now()
	d.lastTrack = autoTrack
	start := d.start
	d.mu.Unlock()

	args := []string{dashboardFlagFromMCP, dashboardFlagFocus}
	if autoTrack {
		args = append(args, dashboardFlagAutoTrack)
	}
	if mode == windowModeIsland {
		args = append(args, dashboardFlagIsland)
	} else if mode == windowModeDashboard {
		args = append(args, dashboardFlagDashboard)
	}
	if alertDistance != nil {
		args = append(args, dashboardFlagAlert+strconv.Itoa(*alertDistance))
	}
	return start(args)
}
