package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
)

//go:embed all:frontend/dist
var assets embed.FS

// version uses semantic-looking three-part numbers. User-facing tags are
// v0.3.1, v0.3.2, …; keep frontend/src/main.js and wails.json in sync.
const version = "0.4.4"

func printCLI(value any, err error) {
	if err != nil {
		code := "browser_error"
		message := err.Error()
		var actionErr *ActionError
		if errors.As(err, &actionErr) {
			code = actionErr.Code
			message = actionErr.Message
		}
		data, _ := json.Marshal(map[string]any{"ok": false, "error": map[string]any{"code": code, "message": message}})
		fmt.Println(string(data))
		os.Exit(1)
	}
	data, _ := json.Marshal(map[string]any{"ok": true, "data": value})
	fmt.Println(string(data))
}

func main() {
	noDashboard := false
	for _, arg := range os.Args[1:] {
		if arg == "--no-dashboard" {
			noDashboard = true
		}
	}
	for _, arg := range os.Args[1:] {
		if arg == "--mcp" {
			if err := runMCP(noDashboard); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			return
		}
		if arg == "--version" {
			fmt.Printf("eleme-agent v%s\n", version)
			return
		}
		if arg == "--help" || arg == "-h" {
			fmt.Print("饿了么 Agent v" + version + "\n\n")
			fmt.Print("  eleme-agent.exe                        打开桌面实时进度面板（单实例，记住上次形态）\n")
			fmt.Print("  eleme-agent.exe --island               以常驻置顶的悬浮灵动岛形态打开\n")
			fmt.Print("  eleme-agent.exe --dashboard            以完整桌面看板形态打开\n")
			fmt.Print("  eleme-agent.exe --mcp                  启动本地 MCP stdio 服务供 Agent 调用\n")
			fmt.Print("  eleme-agent.exe --mcp --no-dashboard   启动 MCP 服务但不自动拉起桌面面板\n")
			fmt.Print("  eleme-agent.exe --track                读取当前官方订单页，输出 JSON（只读）\n")
			fmt.Print("  eleme-agent.exe --observe              观察当前官方页面文字和可操作控件，输出 JSON（只读）\n")
			fmt.Print("  eleme-agent.exe --version              显示版本\n")
			return
		}
		if arg == "--track" || arg == "--snapshot" {
			manager := NewBrowserManager()
			defer manager.Close()
			tracker, err := manager.LiveTracker(context.Background())
			printCLI(tracker, err)
			return
		}
		if arg == "--observe" {
			manager := NewBrowserManager()
			defer manager.Close()
			view, err := manager.Observe(context.Background(), 8000, 120)
			printCLI(view, err)
			return
		}
	}

	if waitPID := parseWaitPIDFlag(os.Args[1:]); waitPID > 0 {
		waitForProcessExit(waitPID, 15*time.Second)
	}
	cleanupOldExecutables("")

	app := NewApp()
	var modeOverride string
	app.startFromMCP, app.startAutoTrack, _, modeOverride = parseDashboardFlags(os.Args[1:])
	if metres, ok := parseAlertDistanceFlag(os.Args[1:]); ok {
		_ = app.SetAlertDistance(metres)
	}
	app.startPayment = slices.Contains(os.Args[1:], dashboardFlagPayment)
	if app.startPayment && modeOverride == "" {
		modeOverride = windowModeIsland // the browser is what the user has to see
	}
	if modeOverride != "" {
		app.windowMode = modeOverride
	}

	startIsland := app.GetWindowMode() == windowModeIsland
	initW, initH := dashboardWidth, dashboardHeight
	minW, minH := dashboardMinWidth, dashboardMinHeight
	if startIsland {
		initW, initH = islandWidth, islandCompactHeight
		minW, minH = 0, 0
	}

	err := wails.Run(&options.App{
		Title:       "饿了么 Agent",
		Width:       initW,
		Height:      initH,
		MinWidth:    minW,
		MinHeight:   minH,
		Frameless:   true,
		AlwaysOnTop: startIsland,
		AssetServer: &assetserver.Options{
			Assets: assets,
		},
		BackgroundColour: &options.RGBA{R: 0, G: 0, B: 0, A: 0},
		Windows: &windows.Options{
			WebviewIsTransparent:              true,
			WindowIsTranslucent:               true,
			BackdropType:                      windows.None,
			DisableFramelessWindowDecorations: true,
		},
		OnStartup:  app.startup,
		OnDomReady: app.domReady,
		OnShutdown: app.shutdown,
		SingleInstanceLock: &options.SingleInstanceLock{
			UniqueId:               dashboardUniqueID,
			OnSecondInstanceLaunch: app.onSecondInstanceLaunch,
		},
		Bind: []interface{}{
			app,
		},
	})

	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
