package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
	"github.com/gofrs/flock"
)

const (
	operationTimeout  = 12 * time.Second
	navigationTimeout = 25 * time.Second
	connectTimeout    = 12 * time.Second
)

func (b *BrowserManager) lock(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case b.op <- struct{}{}:
		if err := b.lockAcrossProcesses(ctx); err != nil {
			<-b.op
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (b *BrowserManager) lockPath() string {
	if strings.TrimSpace(b.portFile) == "" {
		return filepath.Join(".", "eleme-agent-browser-operation.lock")
	}
	return b.portFile + ".lock"
}

func (b *BrowserManager) lockAcrossProcesses(ctx context.Context) error {
	path := b.lockPath()
	if b.processLock == nil || b.processLock.Path() != path {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		b.processLock = flock.New(path, flock.SetPermissions(0o600))
	}
	locked, err := b.processLock.TryLockContext(ctx, 50*time.Millisecond)
	if err != nil {
		return err
	}
	if !locked {
		return ctx.Err()
	}
	return nil
}

func (b *BrowserManager) unlock() {
	if b.processLock != nil && b.processLock.Locked() {
		_ = b.processLock.Unlock()
	}
	<-b.op
}

// ensure connects to the dedicated browser, starting it when it is not running.
func (b *BrowserManager) ensure(ctx context.Context) error { return b.attach(ctx, true) }

// AttachExisting connects only if the dedicated browser is already running. It
// is used by background polling, which must not reopen a window that the user
// has just closed.
func (b *BrowserManager) AttachExisting(ctx context.Context) error { return b.attach(ctx, false) }

func errBrowserClosed() error {
	return &ActionError{Code: "browser_closed", Message: "独立浏览器窗口已关闭或断开。请点击“打开饿了么”，或让 Agent 调用 eleme_open / eleme_open_orders 重新打开。"}
}

func errPaymentOpen() error {
	return &ActionError{Code: "payment_open", Message: "独立浏览器正停在支付页，程序不会打扰付款。请用户在该窗口里完成付款或返回，回到饿了么页面后会自动继续。如果用户已经在手机等别处付过款，点看板或灵动岛上的“已付款”就能看订单。"}
}

func (b *BrowserManager) attach(ctx context.Context, launch bool) error {
	if err := b.lock(ctx); err != nil {
		return err
	}
	defer b.unlock()
	if b.closed {
		return errBrowserClosed()
	}
	if b.ctx != nil {
		// While the user pays, the page is theirs alone: it is neither read nor
		// left. Connecting anew finds another official tab, or says so.
		if page, alive := b.connectedPage(); alive && !b.isPaymentPage(page) {
			return nil
		}
		b.disconnect()
	}

	if endpoint := b.readEndpoint(); endpoint != "" && waitCDP(endpoint, 2*time.Second) == nil {
		return b.connect(endpoint, launch)
	}
	if !launch {
		return errBrowserClosed()
	}

	chromePath, err := findChrome()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(b.profileDir, 0o700); err != nil {
		return err
	}
	port, err := freePort()
	if err != nil {
		return err
	}
	endpoint := "http://127.0.0.1:" + strconv.Itoa(port)
	args := []string{
		"--remote-debugging-port=" + strconv.Itoa(port),
		"--user-data-dir=" + b.profileDir,
		"--no-first-run",
		"--no-default-browser-check",
		// The user normally looks at the dashboard, not at this window. Keep
		// the order page rendering while it is covered or minimized.
		"--disable-background-timer-throttling",
		"--disable-backgrounding-occluded-windows",
		"--disable-renderer-backgrounding",
		"--window-size=440,920",
		"--new-window",
	}
	args = append(append(args, b.launchArgs...), b.homeURL)
	b.chrome = exec.Command(chromePath, args...)
	b.chrome.Stdout = io.Discard
	b.chrome.Stderr = io.Discard
	if err := b.chrome.Start(); err != nil {
		return err
	}
	if err := waitCDP(endpoint, 15*time.Second); err != nil {
		_ = b.chrome.Process.Kill()
		return fmt.Errorf("Chrome 远程调试端口未就绪: %w", err)
	}
	_ = os.MkdirAll(filepath.Dir(b.portFile), 0o700)
	if err := os.WriteFile(b.portFile, []byte(strconv.Itoa(port)), 0o600); err != nil {
		return err
	}
	if err := b.connect(endpoint, true); err != nil {
		return err
	}
	time.Sleep(2 * time.Second)
	return nil
}

// connectionAlive reports whether both the browser and the tab we drive still
// exist. chromedp does not cancel its context when only the tab is closed, and
// commands sent to a closed tab would otherwise wait for a reply forever.
func (b *BrowserManager) connectedPage() (pageURL string, alive bool) {
	if b.ctx.Err() != nil {
		return "", false
	}
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(b.endpoint + "/json/list")
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	var tabs []struct {
		ID  string `json:"id"`
		URL string `json:"url"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tabs); err != nil {
		return "", false
	}
	for _, tab := range tabs {
		if tab.ID == string(b.targetID) {
			return tab.URL, true
		}
	}
	return "", false
}

// bounded runs a chromedp setup step that must use the long-lived context
// itself: chromedp tears the connection down when the context of a first Run
// ends, so a timeout context cannot be passed to it.
func bounded(limit time.Duration, step func() error) error {
	done := make(chan error, 1)
	go func() {
		// Giving up releases the connection under a step that is still running.
		defer func() {
			if r := recover(); r != nil {
				done <- fmt.Errorf("连接独立浏览器失败: %v", r)
			}
		}()
		done <- step()
	}()
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-timer.C:
		return &ActionError{Code: "page_timeout", Message: "独立浏览器里的页面没有响应，可能有弹窗等待处理。请用户查看该窗口，处理后再重试。"}
	}
}

// choosePage picks the tab to work in, preferring the pages where orders are
// placed. paying is true when there is none because the user is on a page where
// they pay. blank is an unused tab.
func (b *BrowserManager) choosePage(targets []*target.Info) (official, blank target.ID, paying bool) {
	for _, info := range targets {
		if info.Type != "page" {
			continue
		}
		parsed, err := url.Parse(info.URL)
		switch {
		case b.isPaymentPage(info.URL):
			paying = true
		case b.managedPageURL(info.URL):
			return info.TargetID, "", false
		case err != nil:
		case official == "" && strings.EqualFold(parsed.Scheme, "https") && isOfficialPageHost(parsed.Hostname()):
			official = info.TargetID
		case blank == "" && info.URL == "about:blank":
			blank = info.TargetID
		}
	}
	return official, blank, paying && official == ""
}

// connect attaches to the official tab. Without one it opens a tab only if
// openTab is set: Chrome can outlive its last window for a while.
func (b *BrowserManager) connect(endpoint string, openTab bool) error {
	allocator, allocCancel := chromedp.NewRemoteAllocator(b.baseCtx, endpoint)
	root, rootCancel := chromedp.NewContext(allocator)
	var targets []*target.Info
	if err := bounded(connectTimeout, func() (err error) {
		targets, err = chromedp.Targets(root)
		return err
	}); err != nil {
		releaseConnection(nil, nil, rootCancel, allocCancel)
		return err
	}
	var targetID, blankID target.ID
	paying, sawPage := false, false
	// A freshly spawned Chrome can briefly expose about:blank before its
	// initial navigation commits. Prefer the official tab and wait briefly.
	for attempt := 0; attempt < 24; attempt++ {
		targetID, blankID, paying = b.choosePage(targets)
		if targetID != "" {
			break
		}
		// A new tab would cover the payment.
		if paying {
			releaseConnection(nil, nil, rootCancel, allocCancel)
			return errPaymentOpen()
		}
		sawPage = sawPage || slices.ContainsFunc(targets, func(info *target.Info) bool { return info.Type == "page" })
		time.Sleep(250 * time.Millisecond)
		targets, _ = chromedp.Targets(root)
	}
	if targetID == "" && !openTab {
		releaseConnection(nil, nil, rootCancel, allocCancel)
		if sawPage {
			return &ActionError{Code: "untrusted_page", Message: "独立浏览器当前页面不是受信任的饿了么官方页面。请先打开饿了么官方页面后再继续。"}
		}
		return errBrowserClosed()
	}
	var ctx context.Context
	var cancel context.CancelFunc
	goHome := targetID == ""
	if goHome {
		targetID = blankID
	}
	if targetID != "" {
		ctx, cancel = chromedp.NewContext(root, chromedp.WithTargetID(targetID))
	} else {
		ctx, cancel = chromedp.NewContext(root)
	}
	b.dialogs.reset()
	chromedp.ListenTarget(ctx, func(ev any) { b.onTargetEvent(ctx, ev) })
	if err := bounded(connectTimeout, func() error { return chromedp.Run(ctx) }); err != nil {
		releaseConnection(ctx, cancel, rootCancel, allocCancel)
		return err
	}
	b.allocCancel = allocCancel
	b.rootCancel = rootCancel
	b.ctx = ctx
	b.cancel = cancel
	b.endpoint = endpoint
	b.targetID = chromedp.FromContext(ctx).Target.TargetID
	// The dedicated window is intentionally phone-shaped so H5 menus render
	// their real mobile layout instead of a stretched desktop fallback.
	metricsCtx, metricsCancel := context.WithTimeout(ctx, operationTimeout)
	defer metricsCancel()
	_ = chromedp.Run(metricsCtx,
		emulation.SetDeviceMetricsOverride(mobileWidth, mobileHeight, 2, true).
			WithScreenWidth(mobileWidth).WithScreenHeight(mobileHeight),
	)
	if goHome { // an empty tab would tell neither the user nor the agent anything
		homeCtx, homeCancel := context.WithTimeout(ctx, operationTimeout)
		defer homeCancel()
		_ = chromedp.Run(homeCtx, chromedp.Navigate(b.homeURL))
	}
	return nil
}

// managedPageURL accepts the configured test origin and the production Ele.me
// origins. It prevents a stale CDP port from attaching to an unrelated page.
func (b *BrowserManager) managedPageURL(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return false
	}
	if home, err := url.Parse(b.homeURL); err == nil &&
		strings.EqualFold(parsed.Scheme, home.Scheme) && strings.EqualFold(parsed.Host, home.Host) {
		return true
	}
	return strings.EqualFold(parsed.Scheme, "https") && isOfficialInteractiveHost(parsed.Hostname())
}

// releaseConnection drops our CDP connection and nothing else. Cancelling a
// chromedp context normally closes its tab. That tab belongs to the user and is
// shared by the desktop app, the MCP server and the CLI, so chromedp has to
// forget about it first.
func releaseConnection(ctx context.Context, cancel, rootCancel, allocCancel context.CancelFunc) {
	// Clear the IDs, not the Target pointer: chromedp's own cleanup may already
	// be reading it when the browser goes away at the same moment.
	if ctx != nil && ctx.Err() == nil {
		if c := chromedp.FromContext(ctx); c != nil && c.Target != nil {
			c.Target.TargetID, c.Target.SessionID = "", ""
		}
	}
	if cancel != nil {
		cancel()
	}
	if rootCancel != nil {
		// This can wait for an allocation that never finished.
		go rootCancel()
	}
	if allocCancel != nil {
		allocCancel()
	}
}

func (b *BrowserManager) disconnect() {
	releaseConnection(b.ctx, b.cancel, b.rootCancel, b.allocCancel)
	b.ctx, b.cancel = nil, nil
	b.rootCancel, b.allocCancel = nil, nil
	b.endpoint, b.targetID = "", ""
	b.dialogs.reset()
}

// Close detaches from the browser. The window and its tabs stay open.
func (b *BrowserManager) Close() {
	b.dialogs.interrupt()
	if err := b.lock(context.Background()); err != nil {
		// Shutdown must still release the local connection if the lock file is
		// unavailable. There is no follow-up operation after Close.
		b.closed = true
		b.disconnect()
		if b.baseCancel != nil {
			b.baseCancel()
			b.baseCancel = nil
		}
		return
	}
	defer b.unlock()
	b.closed = true
	b.disconnect()
	if b.baseCancel != nil {
		b.baseCancel()
		b.baseCancel = nil
	}
}

func (b *BrowserManager) run(ctx context.Context, actions ...chromedp.Action) error {
	return b.runFor(ctx, operationTimeout, actions...)
}

// runFor runs actions on the dedicated tab. It always returns: when the limit
// passes, the caller gives up, the browser goes away, or a dialog needs a human.
func (b *BrowserManager) runFor(caller context.Context, limit time.Duration, actions ...chromedp.Action) error {
	if caller == nil {
		caller = context.Background()
	}
	if err := b.lock(caller); err != nil {
		return err
	}
	defer b.unlock()
	if b.ctx == nil {
		return errBrowserClosed()
	}
	ctx, cancel := context.WithTimeout(b.ctx, limit)
	defer cancel()
	defer context.AfterFunc(caller, cancel)()

	if err := b.dialogs.begin(cancel); err != nil {
		return err
	}
	err := chromedp.Run(ctx, actions...)
	dialogErr := b.dialogs.end()
	switch {
	case err == nil:
		return nil
	case dialogErr != nil:
		return dialogErr
	case caller.Err() != nil:
		return caller.Err()
	case b.ctx.Err() != nil:
		return errBrowserClosed()
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return &ActionError{Code: "page_timeout", Message: fmt.Sprintf("页面在 %d 秒内没有响应。可能是网络较慢或页面卡住，请稍后重试，或让用户查看独立浏览器窗口。", int(limit/time.Second))}
	}
	return err
}

func (b *BrowserManager) navigate(ctx context.Context, rawURL string, settle time.Duration) error {
	return b.navigateMode(ctx, rawURL, settle, true)
}

func (b *BrowserManager) navigateMode(ctx context.Context, rawURL string, settle time.Duration, launch bool) error {
	if err := b.attach(ctx, launch); err != nil {
		return err
	}
	return b.load(ctx, settle, chromedp.Navigate(rawURL))
}

// load runs a navigation. A page whose document has arrived but which is still
// waiting for a slow image is usable, so that case is not treated as a failure.
func (b *BrowserManager) load(ctx context.Context, settle time.Duration, action chromedp.Action) error {
	started := time.Now()
	if err := b.runFor(ctx, navigationTimeout, action); err != nil {
		var actionErr *ActionError
		if !errors.As(err, &actionErr) || actionErr.Code != "page_timeout" {
			return err
		}
		state, readErr := b.readPageStateMode(ctx, false)
		if readErr != nil || state.age() >= time.Since(started) {
			return err
		}
	}
	return b.run(ctx, chromedp.Sleep(settle))
}

// dialogState tracks native JavaScript dialogs, which freeze the page until
// somebody answers them.
type dialogState struct {
	mu     sync.Mutex
	open   *page.EventJavascriptDialogOpening
	notice string
	cancel context.CancelFunc
}

func (d *dialogState) reset() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.open = nil
}

func (d *dialogState) errorLocked() error {
	if d.open == nil {
		return nil
	}
	return &ActionError{Code: "dialog_open", Message: "页面弹出了需要用户决定的对话框：“" + truncateRunes(maskPhones(d.open.Message), 120) + "”。程序不会代为选择，请用户在独立浏览器窗口里处理后再继续。"}
}

func (d *dialogState) begin(cancel context.CancelFunc) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.errorLocked(); err != nil {
		return err
	}
	d.cancel = cancel
	return nil
}

func (d *dialogState) end() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.cancel = nil
	return d.errorLocked()
}

// interrupt stops the operation in flight, if any.
func (d *dialogState) interrupt() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.cancel != nil {
		d.cancel()
	}
}

// takeNotice returns the text of an alert that was closed automatically.
func (d *dialogState) takeNotice() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	notice := d.notice
	d.notice = ""
	return notice
}

// onTargetEvent closes plain alerts, which offer no choice, and remembers their
// text. Anything with a choice is left to the human.
func (b *BrowserManager) onTargetEvent(ctx context.Context, ev any) {
	switch ev := ev.(type) {
	case *page.EventJavascriptDialogOpening:
		if ev.Type == page.DialogTypeAlert {
			b.dialogs.mu.Lock()
			b.dialogs.notice = "页面弹窗提示：" + truncateRunes(maskPhones(ev.Message), 120)
			b.dialogs.mu.Unlock()
			// Listeners must not block, and this command needs the event loop.
			go func() {
				c := chromedp.FromContext(ctx)
				if c == nil || c.Target == nil {
					return
				}
				closeCtx, cancel := context.WithTimeout(ctx, operationTimeout)
				defer cancel()
				_ = page.HandleJavaScriptDialog(true).Do(cdp.WithExecutor(closeCtx, c.Target))
			}()
			return
		}
		b.dialogs.mu.Lock()
		b.dialogs.open = ev
		if b.dialogs.cancel != nil {
			b.dialogs.cancel()
		}
		b.dialogs.mu.Unlock()
	case *page.EventJavascriptDialogClosed:
		b.dialogs.mu.Lock()
		b.dialogs.open = nil
		b.dialogs.mu.Unlock()
	}
}
