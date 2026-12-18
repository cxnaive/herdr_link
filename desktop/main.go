package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"flag"
	"log"
	"runtime"
	"time"

	"github.com/cxnaive/herdr-desktop/internal/pdfview"
	"github.com/cxnaive/herdr-desktop/internal/relay"
	"github.com/cxnaive/herdr-desktop/internal/videoview"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/herdr-terminal"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

//go:embed resources/icon.png
var appIcon []byte

//go:embed mygo.json
var appBuildConfig []byte

func applicationVersion() string {
	var config struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(appBuildConfig, &config); err != nil || config.Version == "" {
		panic("missing desktop build version")
	}
	return config.Version
}

var brandIcon, _ = ui.DecodeBitmap(appIcon)

type entry struct {
	ID     string           `json:"id"`
	Role   string           `json:"role"`
	Text   string           `json:"text"`
	Tools  []map[string]any `json:"tools"`
	Images []any            `json:"images"`
}
type conversation struct {
	agent                       relay.Agent
	entries                     []entry
	draft                       string
	next                        string
	revision                    string
	message                     string
	loading, pending, uncertain bool
	list                        ui.ListState
	md                          *markdown.Options
	mdTarget                    relay.Target
	mdEpoch                     uint64
	folds                       map[string]*bool
	files                       *fileBrowser
	run                         runPresentation
	preparing                   bool
	historyOlder                bool
	historyProgress             float64
	historyCancel               context.CancelFunc
	historyEpoch                uint64
	images                      map[string]*conversationImage
	markdownCache               map[string]renderedText
	blocksCache                 []timelineBlock
	blocksSig                   []entrySignature
	blocksGen                   uint64
	searchCacheGen              uint64
	searchCacheQuery            string
	searchCacheBlocks           []timelineBlock
	toolValueCache              map[string]string
	cachingHistory              bool
	cacheHistoryDirty           bool
	question                    questionForm
	attachments                 []relay.Attachment
	uploading                   bool
	uploadCancel                context.CancelFunc
	uploadProgress              float64
	uploadLabel                 string
	subscription                string
	sequence                    int64
	updating                    bool
	updateCancel                context.CancelFunc
	lastCached                  time.Time
	historyBookmark             historyBookmark
	historyWork                 *historyRecovery
	historyPages, historyCount  int
	resumeOlder                 bool
	historySynchronized         bool
	provisionalIDs              map[string]bool
	searchOpen                  bool
	search                      string
	terminalSearch              string
	terminalSearchOpen          bool
}
type machine struct {
	notifiedTurns        map[string]string
	config               relay.Computer
	session              *relay.Session
	cancel               context.CancelFunc
	agents               []relay.Agent
	workspaces           []relay.Workspace
	status               string
	capabilities         map[string]bool
	profiles             []relay.Profile
	launchDefaults       map[string][]string
	inventoryReady       bool
	protocol             int64
	remote               *relay.TerminalConn
	term                 *terminal.Terminal
	termIdentity         string
	termManualDisconnect string
	termAutoAttempted    string
	termState            string
	pendingSelectPane    string
	opening              bool
	epoch                uint64
	filesystemRead       bool
	fileEpoch            uint64
	fileContext          context.Context
	fileCancel           context.CancelFunc
}
type application struct {
	math                           *nativeMath
	local                          localConnections
	win                            *mygo.Window
	ctx                            context.Context
	cancel                         context.CancelFunc
	store                          *storage
	machines                       []*machine
	chats                          map[string]*conversation
	selectedMachine, selectedAgent string
	sidebar                        float32
	filesSplit                     float32
	mode                           int
	query                          string
	pairing                        bool
	pairName, pairLink             string
	pairBusy                       bool
	status                         string
	details                        bool
	files                          bool
	collapsed                      map[string]bool
	refreshCount                   int
	imagePreview                   *conversationImage
	imageZoom                      float64
	demo                           bool
	management                     *managementDialog
	toolsPanel                     *toolsPanel
	projectDialog                  *projectDialog
	deviceDialog                   *deviceDialog
	fileAccessDialog               *fileAccessDialog
	operations                     map[string]string
	busyOperations                 map[string]bool
	appearance                     appearanceSettings
	appearanceOpen                 bool
	appearanceMessage              string
	systemDark                     bool
	storeSlow                      bool
	storeError                     string
	storeLoadEpoch                 uint64
	openStore                      func() (*storage, error)
	windowReady                    bool
	preferencesReady               bool
}

const storageSlowThreshold = 4 * time.Second

func storageSlowHint(goos string) string {
	switch goos {
	case "linux":
		return "正在等待系统密钥环解锁。若未弹出密码框，请打开「密码和密钥」解锁「登录」密钥环，或在终端运行 systemctl --user restart gnome-keyring-daemon 后点击重试。"
	case "darwin":
		return "正在等待 macOS 钥匙串解锁或授权，请查看系统弹窗并允许访问；完成后会自动继续。"
	case "windows":
		return "正在等待 Windows 凭据管理器响应，请检查是否有系统提示窗口，或稍后点击重试。"
	default:
		return "正在等待系统凭据服务响应，请确认系统密钥环已解锁，或点击重试。"
	}
}

func (a *application) startStorageLoad() {
	if a.demo || a.store != nil {
		return
	}
	a.storeLoadEpoch++
	epoch := a.storeLoadEpoch
	a.storeSlow = false
	a.storeError = ""
	a.status = "正在打开本机凭据…"
	opener := a.openStore
	if opener == nil {
		opener = openStorage
	}
	update := func(fn func()) {
		if a.win != nil {
			a.win.Update(fn)
		} else {
			fn()
		}
	}
	var slowTimer *time.Timer
	if a.win != nil {
		slowTimer = time.AfterFunc(storageSlowThreshold, func() {
			update(func() {
				if a.storeLoadEpoch != epoch || a.store != nil || a.storeError != "" {
					return
				}
				a.storeSlow = true
				a.status = storageSlowHint(runtime.GOOS)
				if a.windowReady {
					a.win.Show()
				}
			})
		})
	}
	run := func() {
		s, err := opener()
		if slowTimer != nil {
			slowTimer.Stop()
		}
		update(func() {
			if a.storeLoadEpoch != epoch || a.store != nil {
				return
			}
			a.preferencesReady = true
			a.storeSlow = false
			defer func() {
				if a.windowReady && a.win != nil {
					a.win.Show()
				}
			}()
			if err != nil {
				a.storeError = err.Error()
				a.status = "无法打开本机加密存储：" + err.Error()
				return
			}
			a.storeError = ""
			a.store = s
			a.collapsed = s.sidebarGroups()
			a.operations = s.operations()
			a.appearance = s.appearance()
			a.applyAppearance()
			a.status = ""
			for _, c := range s.computers() {
				m := &machine{config: c, status: "未连接"}
				a.machines = append(a.machines, m)
				a.connect(m)
			}
			if len(a.machines) == 0 {
				a.pairing = true
				if localRelaySupported() {
					a.findLocalRelays()
				}
			}
		})
	}
	if a.win != nil {
		go run()
	} else {
		run()
	}
}

func newApplication(demo bool) *application {
	ctx, cancel := context.WithCancel(context.Background())
	return &application{ctx: ctx, cancel: cancel, sidebar: 260, filesSplit: 63, chats: map[string]*conversation{}, collapsed: map[string]bool{}, operations: map[string]string{}, busyOperations: map[string]bool{}, appearance: appearanceSettings{}.normalized(), demo: demo, status: "正在打开本机凭据…"}
}
func main() {
	log.Println("Herdr Desktop starting")
	demo := flag.Bool("demo", false, "show isolated example conversations and an explicitly local native terminal")
	flag.Parse()
	app := newApplication(*demo)
	if err := pdfview.Register(); err != nil {
		log.Fatal(err)
	}
	mygo.App.SetName("Herdr Desktop")
	mygo.App.SetVersion(applicationVersion())
	mygo.App.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
		{Role: mygo.RoleAppMenu}, {Role: mygo.RoleEditMenu},
		{Label: "视图", Submenu: []*mygo.MenuItem{
			{Label: "外观…", Click: func(_ *mygo.MenuItem, _ *mygo.Window) { app.appearanceOpen = true; app.win.Invalidate() }},
			{Label: "对话", Accelerator: "CmdOrCtrl+1", Click: func(_ *mygo.MenuItem, _ *mygo.Window) { app.setMode(0); app.win.Invalidate() }},
			{Label: "终端", Accelerator: "CmdOrCtrl+2", Click: func(_ *mygo.MenuItem, _ *mygo.Window) { app.setMode(1); app.win.Invalidate() }},
			{Type: mygo.MenuItemSeparator},
			{Label: "放大", Accelerator: "CmdOrCtrl+=", Click: func(_ *mygo.MenuItem, _ *mygo.Window) { app.adjustZoom(zoomStep); app.win.Invalidate() }},
			{Label: "缩小", Accelerator: "CmdOrCtrl+-", Click: func(_ *mygo.MenuItem, _ *mygo.Window) { app.adjustZoom(-zoomStep); app.win.Invalidate() }},
			{Label: "实际大小", Accelerator: "CmdOrCtrl+0", Click: func(_ *mygo.MenuItem, _ *mygo.Window) { app.resetZoom(); app.win.Invalidate() }},
		}}, {Role: mygo.RoleWindowMenu},
	}))
	mygo.App.WhenReady(func() {
		app.systemDark = mygo.Theme.IsDark()
		mygo.Theme.OnUpdated(func() {
			if mygo.Theme.Source() == mygo.ThemeSystem {
				app.systemDark = mygo.Theme.IsDark()
			}
			app.applyTerminalAppearance()
			if app.win != nil {
				app.win.Invalidate()
			}
		})
		log.Println("Creating native window")
		app.win = mygo.NewWindow(mygo.WindowOptions{Title: "Herdr Desktop", Width: 1440, Height: 900, MinWidth: 800, MinHeight: 560, StateKey: "main", Content: ui.View(app.view)})
		if err := app.win.SetIcon(appIcon); err != nil {
			log.Printf("window icon: %v", err)
		}
		app.windowReady, app.preferencesReady = false, app.demo
		app.win.OnReadyToShow(func() {
			app.windowReady = true
			if app.preferencesReady || app.storeSlow {
				app.win.Show()
			}
		})
		app.win.OnClosed(app.shutdown)
		app.win.OnFileDrop(func(e *mygo.FileDropEvent) {
			if app.mode == 0 && !app.pairing && app.management == nil && app.projectDialog == nil && app.deviceDialog == nil && app.toolsPanel == nil && app.imagePreview == nil && app.fileAccessDialog == nil && !app.appearanceOpen {
				app.uploadPaths(e.Paths)
			}
		})
		if app.demo {
			app.loadDemo()
			app.win.Invalidate()
			return
		}
		app.startStorageLoad()
		go func() {
			tick := time.NewTicker(time.Second)
			defer tick.Stop()
			for {
				select {
				case <-app.ctx.Done():
					return
				case <-tick.C:
					app.win.Update(func() {
						app.refreshCount++
						app.refreshRun()
						if app.mode == 0 && !app.pairing {
							app.syncConversation()
						}
					})
				}
			}
		}()
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
func (a *application) shutdown() {
	a.cancel()
	for _, chat := range a.chats {
		if chat.files != nil {
			chat.files.closePreview()
		}
	}
	videoview.Shutdown()
	for _, m := range a.machines {
		if m.cancel != nil {
			m.cancel()
		}
		if m.remote != nil {
			m.remote.Close()
		}
		if m.term != nil {
			m.term.Close()
		}
		if m.session != nil {
			m.session.Close()
		}
	}
	a.saveCurrentDraft()
}
