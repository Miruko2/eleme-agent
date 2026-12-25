package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

const (
	dashboardWidth       = 1240
	dashboardHeight      = 850
	dashboardMinWidth    = 1040
	dashboardMinHeight   = 700
	islandWidth          = 420
	islandCompactHeight  = 88
	islandExpandedHeight = 252
)

// MonitoringState describes whether the dashboard is actively polling so the
// frontend stays in sync when monitoring starts automatically from MCP.
type MonitoringState struct {
	Active   bool   `json:"active"`
	Interval int    `json:"interval"`
	Note     string `json:"note"`
}

// App exposes desktop controls to the Wails frontend and emits live tracker
// snapshots. The browser automation lives in BrowserManager, shared in spirit
// (same dedicated Chrome profile) with the MCP process.
type App struct {
	ctx     context.Context
	browser *BrowserManager

	startFromMCP   bool
	startAutoTrack bool
	startPayment   bool

	windowMu   sync.Mutex
	windowMode string
	island     islandState
	grabbed    atomic.Bool

	addressMu sync.Mutex
	addresses []AddressOption // as last read; they are never written to disk
	picking   atomic.Bool     // the browser is busy with the address page

	payMu sync.Mutex
	pay   payWatch

	monitorMu     sync.Mutex
	monitorCancel context.CancelFunc
	monitorEvery  int
	monitorActive bool
	monitorNote   string
	reopenOrder   atomic.Bool // the user asked for the order page, so open the order at once

	alertMu    sync.Mutex
	watch      orderWatch
	sight      sightWatch
	alertM     int
	pending    *pendingNotification
	notifyInit sync.Once
	notifyErr  error
	notify     func(title, body string) error

	updater *appUpdater
}

// alertProblem is shown on the dashboard and the island, because the failed
// notification itself cannot say so.
const alertProblem = "Windows 系统通知发不出去，请留意这里的进度。"

type pendingNotification struct {
	title string
	body  string
	blind bool // about a gap in the tracking, and pointless once that is over
}

func NewApp() *App {
	a := &App{
		browser:      NewBrowserManager(),
		windowMode:   windowModeDashboard,
		monitorEvery: 5,
		monitorNote:  "尚未开启",
	}
	a.notify = a.systemNotification
	a.updater = newAppUpdater(version, func(status UpdateStatus) {
		if a.ctx != nil {
			runtime.EventsEmit(a.ctx, "eleme-update", status)
		}
	})
	if prefs, err := a.browser.prefs.Load(); err == nil {
		a.alertM = prefs.AlertM
		if prefs.IslandDock == edgeLeft || prefs.IslandDock == edgeRight {
			a.island.dock = prefs.IslandDock
		}
		if prefs.WindowMode != "" {
			a.windowMode = normalizeSavedWindowMode(prefs.WindowMode)
		}
	}
	return a
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
}

func (a *App) domReady(ctx context.Context) {
	a.ctx = ctx
	mode := a.GetWindowMode()
	if isIslandMode(mode) {
		a.applyWindowMode(windowModeIsland, false)
		go a.holdIsland()
	} else {
		a.emitWindowMode(mode)
	}
	go a.checkUpdateOnStartup(ctx)
	if a.startPayment {
		a.askPayment()
		return
	}
	if a.startAutoTrack {
		a.ensureMonitoring()
		return
	}
	if a.startFromMCP {
		go a.syncTrackerOnce()
	}
}

func (a *App) onSecondInstanceLaunch(data options.SecondInstanceData) {
	fromMCP, autoTrack, focus, modeOverride := parseDashboardFlags(data.Args)
	if metres, ok := parseAlertDistanceFlag(data.Args); ok {
		_ = a.SetAlertDistance(metres)
	}
	if modeOverride != "" {
		a.SetWindowMode(modeOverride)
	}
	if !fromMCP || focus {
		a.bringToFront()
	}
	if slices.Contains(data.Args, dashboardFlagPayment) {
		a.askPayment()
		return
	}
	if autoTrack {
		a.ensureMonitoring()
		return
	}
	if fromMCP {
		go a.syncTrackerOnce()
	}
}

func (a *App) isIslandMode() bool {
	return isIslandMode(a.GetWindowMode())
}

func (a *App) bringToFront() {
	if a.ctx == nil {
		return
	}
	runtime.WindowUnminimise(a.ctx)
	runtime.WindowShow(a.ctx)
	runtime.Show(a.ctx)
	a.revealIsland()
	runtime.WindowSetAlwaysOnTop(a.ctx, true)
	if !a.isIslandMode() {
		runtime.WindowSetAlwaysOnTop(a.ctx, false)
	}
}

// GetWindowMode returns the current form of the window: "dashboard", "island",
// "island-expanded", "island-side-left" or "island-tucked-top" and the like.
func (a *App) GetWindowMode() string {
	a.windowMu.Lock()
	defer a.windowMu.Unlock()
	if a.windowMode == "" {
		return windowModeDashboard
	}
	return a.windowMode
}

// SetWindowMode switches between the full desktop dashboard and the always-on-top
// floating island, and returns the exact form: the island keeps the edge of the
// screen it was docked to.
func (a *App) SetWindowMode(mode string) string {
	return a.applyWindowMode(mode, true)
}

func (a *App) applyWindowMode(mode string, persist bool) string {
	var work box
	scale, movable := 1.0, false
	if a.ctx != nil {
		if runtime.WindowIsMaximised(a.ctx) {
			runtime.WindowUnmaximise(a.ctx)
		}
		_, work, scale, movable = ownFrame()
	}
	a.windowMu.Lock()
	prev := a.windowMode
	mode = a.island.resolve(mode)
	if isTucked(mode) && a.ctx != nil && !movable {
		a.windowMu.Unlock()
		runtime.WindowMinimise(a.ctx)
		return prev
	}
	a.windowMode = mode
	isNew := a.island.home == (box{})
	var to box
	if isIslandMode(mode) && movable {
		if isNew || !isIslandMode(prev) && !work.holds(a.island.home) {
			a.island.start(work, scale)
		}
		to = a.island.place(mode, work, scale)
	} else if isIslandMode(mode) {
		a.island.home = box{W: 1} // from now on it stays where the user puts it
	}
	a.windowMu.Unlock()

	if persist && a.browser != nil && a.browser.prefs != nil {
		_ = a.browser.prefs.SaveWindowMode(mode)
	}
	if a.ctx == nil {
		return mode
	}
	runtime.WindowSetMaxSize(a.ctx, 0, 0)
	ordinaryWindow(!isIslandMode(mode))
	switch {
	case isIslandMode(mode):
		if runtime.WindowIsMinimised(a.ctx) {
			runtime.WindowUnminimise(a.ctx)
		}
		runtime.WindowSetMinSize(a.ctx, 1, 1) // 0 would mean the system's own minimum
		if movable {
			floatOwnWindow(to)
		} else {
			height := islandCompactHeight
			if mode == windowModeIslandExpanded {
				height = islandExpandedHeight
			}
			runtime.WindowSetSize(a.ctx, islandWidth, height)
			if !isIslandMode(prev) || isNew {
				a.positionIslandTopCenter()
			}
			runtime.WindowSetAlwaysOnTop(a.ctx, true)
		}
	default:
		runtime.WindowSetAlwaysOnTop(a.ctx, false)
		runtime.WindowSetMinSize(a.ctx, dashboardMinWidth, dashboardMinHeight)
		runtime.WindowSetSize(a.ctx, dashboardWidth, dashboardHeight)
		runtime.WindowCenter(a.ctx)
	}
	a.emitWindowMode(mode)
	return mode
}

// holdIsland keeps the island in its place after the start. Desktop tools such as
// docks can put a new window back where it first appeared, several times during
// its first second, so this goes on until the window has been left alone.
func (a *App) holdIsland() {
	const step = 30 * time.Millisecond
	quiet := time.Duration(0)
	for deadline := time.Now().Add(5 * time.Second); quiet < 750*time.Millisecond && time.Now().Before(deadline); quiet += step {
		time.Sleep(step)
		if a.ctx.Err() != nil || mouseHeld() {
			return
		}
		win, _, _, ok := ownFrame()
		a.windowMu.Lock()
		to, island := a.island.placed, isIslandMode(a.windowMode)
		a.windowMu.Unlock()
		if !ok || !island {
			return
		}
		if win != to {
			floatOwnWindow(to)
			quiet = 0
		}
	}
}

// emitWindowMode also tells the edge, which the name of the expanded form lacks.
func (a *App) emitWindowMode(mode string) {
	a.windowMu.Lock()
	dock := a.island.dock
	a.windowMu.Unlock()
	runtime.EventsEmit(a.ctx, "eleme-window-mode", mode, dock)
}

// SetIslandVertical stands the island up at the nearer edge of the screen, or
// lays it down again at the top.
func (a *App) SetIslandVertical(vertical bool) string {
	win, work, scale, ok := ownFrame()
	if !ok {
		return a.GetWindowMode()
	}
	dock := ""
	if vertical {
		dock = edgeRight
		if win.X+win.W/2 < work.X+work.W/2 {
			dock = edgeLeft
		}
	}
	a.windowMu.Lock()
	a.island.dock = dock
	a.island.start(work, scale)
	a.windowMu.Unlock()
	_ = a.browser.prefs.SaveIslandDock(dock)
	return a.applyWindowMode(windowModeIsland, true)
}

// IslandGrabbed is called when the user presses the mouse on the island. The
// system moves the window itself, so what matters is where it is afterwards.
func (a *App) IslandGrabbed() {
	if a.ctx == nil || !a.grabbed.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer a.grabbed.Store(false)
		for deadline := time.Now().Add(time.Minute); mouseHeld() && time.Now().Before(deadline); {
			time.Sleep(20 * time.Millisecond)
		}
		time.Sleep(60 * time.Millisecond) // the system finishes its move first
		if a.ctx.Err() == nil {
			a.dropIsland()
		}
	}()
}

func (a *App) dropIsland() {
	win, work, scale, ok := ownFrame()
	if !ok {
		return
	}
	a.windowMu.Lock()
	mode, moved := a.island.drop(a.windowMode, win, work, scale)
	dock := a.island.dock
	a.windowMu.Unlock()
	if !moved || !isIslandMode(mode) {
		return
	}
	_ = a.browser.prefs.SaveIslandDock(dock)
	form := windowModeIsland
	switch {
	case isTucked(mode):
		form = windowModeIslandTucked
	case mode == windowModeIslandExpanded:
		form = mode
	}
	a.applyWindowMode(form, false)
}

// revealIsland brings the island back when there is something to see.
func (a *App) revealIsland() {
	if a.ctx == nil {
		return
	}
	if mode := a.GetWindowMode(); isTucked(mode) || isIslandMode(mode) && runtime.WindowIsMinimised(a.ctx) {
		a.applyWindowMode(windowModeIsland, false)
	}
}

// askPayment makes it clear to the user that it is their turn to pay.
func (a *App) askPayment() {
	a.payMu.Lock()
	a.pay.asked = true
	a.payMu.Unlock()
	a.revealIsland()
	a.ensureMonitoring()
	go a.syncTrackerOnce()
}

// notePayment marks a reading that waits for the payment, and tells the frontend
// when it is done.
func (a *App) notePayment(tracker *Tracker) {
	a.payMu.Lock()
	ready, done := a.pay.step(tracker)
	a.payMu.Unlock()
	tracker.PayReady = ready
	if done && a.ctx != nil {
		runtime.EventsEmit(a.ctx, "eleme-paid")
	}
}

// ShowBrowser brings the browser window to the user, exactly as it is.
func (a *App) ShowBrowser() error {
	return a.browser.ShowWindow(true)
}

func (a *App) positionIslandTopCenter() {
	if a.ctx == nil {
		return
	}
	screens, err := runtime.ScreenGetAll(a.ctx)
	if err != nil || len(screens) == 0 {
		runtime.WindowSetPosition(a.ctx, 420, 14)
		return
	}
	chosen := screens[0]
	for _, s := range screens {
		if s.IsCurrent {
			chosen = s
			break
		}
		if s.IsPrimary {
			chosen = s
		}
	}
	x, y := islandTopCenterPos(chosen)
	runtime.WindowSetPosition(a.ctx, x, y)
}

// islandTopCenterPos computes physical monitor-relative coordinates for the
// Dynamic Island at the top-center of a screen across arbitrary DPI scales.
func islandTopCenterPos(screen runtime.Screen) (int, int) {
	physW := screen.PhysicalSize.Width
	if physW <= 0 {
		physW = screen.Width
	}
	scale := 1.0
	if screen.Size.Width > 0 && physW > 0 {
		scale = float64(physW) / float64(screen.Size.Width)
	}
	physIslandW := int(float64(islandWidth) * scale)
	x := (physW - physIslandW) / 2
	if x < 0 {
		x = 0
	}
	y := int(12 * scale)
	return x, y
}

// MinimizeWindow minimizes the frameless desktop window.
func (a *App) MinimizeWindow() {
	if a.ctx != nil {
		runtime.WindowMinimise(a.ctx)
	}
}

// CloseWindow exits the desktop dashboard cleanly.
func (a *App) CloseWindow() {
	if a.ctx != nil {
		runtime.Quit(a.ctx)
	}
}

func (a *App) ensureMonitoring() {
	a.monitorMu.Lock()
	active := a.monitorActive
	every := a.monitorEvery
	a.monitorMu.Unlock()
	if active {
		return
	}
	if every < 3 {
		every = 5
	}
	a.StartMonitoring(every)
}

func (a *App) syncTrackerOnce() {
	if a.ctx == nil {
		return
	}
	ctx, cancel := context.WithTimeout(a.ctx, 8*time.Second)
	defer cancel()
	if tracker, err := a.browser.TrackerExisting(ctx); err == nil && a.ctx.Err() == nil {
		a.notePayment(tracker)
		runtime.EventsEmit(a.ctx, "eleme-tracker", tracker)
	}
}

// GetMonitoringState returns the current live-tracking state for frontend sync.
func (a *App) GetMonitoringState() MonitoringState {
	a.monitorMu.Lock()
	defer a.monitorMu.Unlock()
	return MonitoringState{
		Active:   a.monitorActive,
		Interval: a.monitorEvery,
		Note:     a.monitorNote,
	}
}

func (a *App) shutdown(_ context.Context) {
	a.StopMonitoring()
	a.browser.Close()
}

// OpenEleme starts or attaches to the dedicated visible Chrome profile and
// opens the public Ele.me page, set to the address that was used last. The user
// completes sign-in in that window.
func (a *App) OpenEleme() (*Tracker, error) {
	a.bringBrowser()
	return a.browser.OpenHome(a.ctx)
}

// bringBrowser shows the browser window to somebody who asked for it. It does so
// before the page loads: right after the click Windows still lets this program
// pass on the keyboard focus.
func (a *App) bringBrowser() {
	_ = a.browser.ensure(a.ctx) // the step that follows reports any problem
	_ = a.browser.ShowWindow(true)
}

// OpenOrders is also the button for "I have paid". Then the dashboard shows the
// order, and the browser may stay where it is.
func (a *App) OpenOrders() (*Tracker, error) {
	a.payMu.Lock()
	paying := a.pay.paying
	a.payMu.Unlock()
	if !paying {
		a.bringBrowser()
	}
	if err := a.browser.OpenOrdersAfterPaying(a.ctx); err != nil {
		return nil, err
	}
	a.reopenOrder.Store(true)
	return a.browser.Tracker(a.ctx)
}

func (a *App) GetTracker() (*Tracker, error) {
	if a.ctx == nil {
		return nil, fmt.Errorf("应用尚未就绪")
	}
	return a.browser.Tracker(a.ctx)
}

// GetSavedAddress returns only the locally remembered address label + opaque
// ID. It is available before Chrome starts and never touches the network.
func (a *App) GetSavedAddress() (*SavedAddress, error) {
	return a.browser.SavedAddressPreference(), nil
}

// ListAddresses reads the official saved addresses for the dashboard. An order
// that is being followed is opened again afterwards.
func (a *App) ListAddresses() (*AddressList, error) {
	a.picking.Store(true)
	defer a.picking.Store(false)
	state, err := a.browser.readPageStateRetry(a.ctx)
	if err != nil {
		return nil, err
	}
	kind, label := ClassifyPage(state.URL)
	if isOrdering(kind) {
		return nil, fmt.Errorf("独立浏览器正停在%s，读取地址会离开那里。请先点好这一单，或点“打开饿了么”回到首页再选", label)
	}
	list, err := a.browser.ListAddresses(a.ctx)
	if errorCodeOf(err) == "login_required" {
		_ = a.browser.ShowWindow(true)
		return nil, errors.New("需要先登录。请在弹出的独立浏览器窗口里登录，然后回来重试")
	}
	if kind == "orders" || kind == "order_detail" {
		if openErr := a.browser.OpenOrders(a.ctx); openErr == nil {
			a.reopenOrder.Store(true)
		}
	}
	if err != nil {
		return nil, err
	}
	a.addressMu.Lock()
	a.addresses = list.Addresses
	a.addressMu.Unlock()
	return list, nil
}

// isOrdering is true on pages that somebody is choosing or checking food on.
func isOrdering(kind string) bool {
	return kind == "search" || kind == "restaurant" || kind == "cart" || kind == "checkout"
}

// AddressChoice is what became of an address chosen on the dashboard.
type AddressChoice struct {
	Saved   *SavedAddress `json:"saved"`
	Applied bool          `json:"applied"` // also selected on the official page
	Notice  string        `json:"notice"`
}

// ChooseAddress makes a listed address the one that orders go to. It is selected
// on the official page at once if that disturbs nothing, or else when the home
// page is opened for the next order.
func (a *App) ChooseAddress(addressID string) (*AddressChoice, error) {
	a.addressMu.Lock()
	index := slices.IndexFunc(a.addresses, func(option AddressOption) bool { return option.ID == addressID })
	var chosen AddressOption
	if index >= 0 {
		chosen = a.addresses[index]
	}
	a.addressMu.Unlock()
	if index < 0 {
		return nil, errors.New("地址列表已经变了，请刷新后再选")
	}
	prefs, err := a.browser.prefs.SaveDefault(chosen.saved(""), false)
	if err != nil {
		return nil, err
	}
	choice := &AddressChoice{Saved: prefs.Default, Notice: "已记下，下次点单会送到这里"}

	a.picking.Store(true)
	defer a.picking.Store(false)
	state, err := a.browser.readPageStateMode(a.ctx, false)
	if err != nil {
		if isPaymentOpen(err) {
			choice.Notice = "已记下，下一单起使用；正在付款的这一单不变"
		}
		return choice, nil
	}
	switch kind, _ := ClassifyPage(state.URL); {
	case isOrdering(kind):
		choice.Notice = "已记下，下一单起使用。正在点的这一单要换地址，请告诉 Agent"
	case kind == "home" || kind == "addresses":
		if _, err := a.browser.SelectAddress(a.ctx, addressID, ""); err != nil {
			choice.Notice = "已记下，但官方页面上还没换成功：" + err.Error()
		} else {
			choice.Applied, choice.Notice = true, "已在官方页面选好，之后点单都送到这里"
		}
	}
	return choice, nil
}

// GetAlertDistance returns how close the rider must be, in metres, for the extra
// notification; 0 means only the end of the order is announced.
func (a *App) GetAlertDistance() int {
	a.alertMu.Lock()
	defer a.alertMu.Unlock()
	return a.alertM
}

// SetAlertDistance changes and remembers that distance.
func (a *App) SetAlertDistance(metres int) error {
	if metres < 0 || metres > 5000 {
		return fmt.Errorf("提醒距离应在 0 到 5000 米之间")
	}
	a.alertMu.Lock()
	defer a.alertMu.Unlock()
	if err := a.browser.prefs.SaveAlertDistance(metres); err != nil {
		return err
	}
	a.alertM = metres
	return nil
}

// alert shows a system notification when a reading brings news worth it.
func (a *App) alert(tracker *Tracker) {
	a.alertMu.Lock()
	defer a.alertMu.Unlock()
	if a.notifyErr != nil {
		tracker.AlertProblem = alertProblem
	}
	if a.pending != nil && a.pending.blind && tracker.Order != nil && !tracker.Stale {
		a.pending = nil
	}
	if a.pending != nil {
		if err := a.notify(a.pending.title, a.pending.body); err != nil {
			tracker.AlertProblem = alertProblem
			return
		}
		a.pending = nil
	}
	event, next := a.watch.preview(tracker, a.alertM)
	a.watch = next
	blind := a.sight.step(next.active, tracker, time.Now())
	var news pendingNotification
	switch {
	case event != "":
		news.title, news.body = alertText(event, tracker.Order)
	case blind:
		news.title, news.body = blindText(tracker)
		news.blind = true
	default:
		return
	}
	a.revealIsland()
	if err := a.notify(news.title, news.body); err != nil {
		a.pending = &news
		tracker.AlertProblem = alertProblem
	}
}

func (a *App) systemNotification(title, body string) error {
	if a.notifyErr != nil {
		return a.notifyErr
	}
	return runtime.SendNotification(a.ctx, runtime.NotificationOptions{ID: "eleme-order", Title: title, Body: body})
}

// GetSnapshot is kept as a compatibility alias for earlier frontends.
func (a *App) GetSnapshot() (*Tracker, error) {
	return a.GetTracker()
}

// StartMonitoring polls the rendered page and emits snapshots to the UI.
// It never calls private APIs or mutates the order.
func (a *App) StartMonitoring(intervalSeconds int) string {
	if a.ctx == nil {
		return "应用尚未就绪"
	}
	if intervalSeconds < 3 {
		intervalSeconds = 3
	}
	if intervalSeconds > 300 {
		intervalSeconds = 300
	}

	a.alertMu.Lock()
	a.sight = sightWatch{} // time spent paused is not a gap
	a.alertMu.Unlock()

	a.notifyInit.Do(func() { a.notifyErr = runtime.InitializeNotifications(a.ctx) })

	note := fmt.Sprintf("实时追踪已开启 · 每 %d 秒读取一次", intervalSeconds)
	if a.notifyErr != nil {
		note += " · 系统通知不可用"
	}

	a.monitorMu.Lock()
	if a.monitorCancel != nil {
		a.monitorCancel()
	}
	ctx, cancel := context.WithCancel(a.ctx)
	a.monitorCancel = cancel
	a.monitorEvery = intervalSeconds
	a.monitorActive = true
	a.monitorNote = note
	a.monitorMu.Unlock()

	runtime.EventsEmit(a.ctx, "eleme-monitoring", MonitoringState{
		Active:   true,
		Interval: intervalSeconds,
		Note:     note,
	})

	go func() {
		ticker := time.NewTicker(time.Duration(intervalSeconds) * time.Second)
		defer ticker.Stop()
		// Pressing the button may open the browser. After that a missing window
		// means the user closed it, so it is reported and not reopened.
		launch := true
		var focus orderFocus
		for {
			if !a.picking.Load() {
				if a.reopenOrder.Swap(false) {
					focus = orderFocus{}
				}
				tracker := a.pollTracker(ctx, launch, &focus)
				launch = false
				if ctx.Err() == nil && !a.picking.Load() {
					a.alert(tracker)
					a.notePayment(tracker)
					runtime.EventsEmit(a.ctx, "eleme-tracker", tracker)
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()

	return note
}

// pollTracker takes one reading for the dashboard. Failures are returned as a
// tracker too, so the dashboard can show them.
func (a *App) pollTracker(ctx context.Context, launch bool, focus *orderFocus) *Tracker {
	err := a.browser.attach(ctx, launch)
	if err == nil {
		err = a.browser.keepOrderOpen(ctx, focus)
	}
	var tracker *Tracker
	if err == nil {
		tracker, err = a.browser.LiveTrackerExisting(ctx)
	}
	if err == nil {
		return tracker
	}
	failed := &Tracker{
		PageKind:  "error",
		PageLabel: "暂时无法读取",
		Notice:    "没有连接到独立浏览器窗口。点击“打开饿了么”重新连接。",
		Error:     err.Error(),
		UpdatedAt: nowRFC3339(),

		SavedAddress: a.browser.SavedAddressPreference(),
	}
	var actionErr *ActionError
	if errors.As(err, &actionErr) {
		failed.Notice = actionErr.Message
		if actionErr.Code == "payment_open" { // nothing is wrong with the connection
			failed.PageKind, failed.PageLabel, failed.Error = "payment", "支付页", ""
		}
	}
	return failed
}

func (a *App) StopMonitoring() string {
	a.monitorMu.Lock()
	if a.monitorCancel != nil {
		a.monitorCancel()
		a.monitorCancel = nil
	}
	a.monitorActive = false
	a.monitorNote = "已暂停实时追踪"
	every := a.monitorEvery
	a.monitorMu.Unlock()
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, "eleme-monitoring", MonitoringState{
			Active:   false,
			Interval: every,
			Note:     "已暂停实时追踪",
		})
	}
	return "已暂停实时追踪"
}

func (a *App) GetMCPCommand() string {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return "eleme-agent.exe --mcp"
	}
	return fmt.Sprintf("\"%s\" --mcp", exe)
}

func (a *App) checkUpdateOnStartup(ctx context.Context) {
	if a.updater == nil {
		return
	}
	select {
	case <-ctx.Done():
		return
	case <-time.After(2 * time.Second):
	}
	_, _ = a.updater.Check(ctx, false)
}

// GetUpdateStatus returns the latest cached GitHub Release update status.
func (a *App) GetUpdateStatus() UpdateStatus {
	if a.updater == nil {
		return UpdateStatus{State: "idle", CurrentVersion: normalizeVersionTag(version), ReleaseURL: defaultReleasesPageURL}
	}
	return a.updater.Status()
}

// CheckForUpdate manually checks GitHub Releases for a newer version.
func (a *App) CheckForUpdate() UpdateStatus {
	if a.updater == nil || a.ctx == nil {
		return a.GetUpdateStatus()
	}
	status, _ := a.updater.Check(a.ctx, true)
	return status
}

// ApplyUpdate downloads the latest verified release binary, replaces the
// running executable safely, and restarts into the new version.
func (a *App) ApplyUpdate() UpdateStatus {
	if a.updater == nil || a.ctx == nil {
		return a.GetUpdateStatus()
	}
	relaunchArgs := []string{dashboardFlagDashboard}
	if a.isIslandMode() {
		relaunchArgs[0] = dashboardFlagIsland
	}
	a.monitorMu.Lock()
	tracking := a.monitorActive
	a.monitorMu.Unlock()
	if tracking {
		relaunchArgs = append(relaunchArgs, dashboardFlagAutoTrack)
	}
	status, err := a.updater.Apply(a.ctx, relaunchArgs)
	if err == nil && status.State == "restarting" {
		ctx := a.ctx
		go func() {
			time.Sleep(180 * time.Millisecond)
			runtime.Quit(ctx)
		}()
	}
	return status
}

// OpenReleasesPage opens the official GitHub Releases page in the user's
// default browser as a manual download fallback.
func (a *App) OpenReleasesPage() {
	if a.ctx == nil {
		return
	}
	target := defaultReleasesPageURL
	if a.updater != nil {
		if candidate := a.updater.Status().ReleaseURL; isAllowedReleasePageURL(candidate) {
			target = candidate
		}
	}
	runtime.BrowserOpenURL(a.ctx, target)
}
