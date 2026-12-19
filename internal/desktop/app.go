package desktop

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gemini-bridge/internal/bridge"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	pageTasks     = "tasks"
	pageTools     = "tools"
	pageMCP       = "mcp"
	pageWorkspace = "workspace"
	pageSecurity  = "security"
	pageAudit     = "audit"

	taskTabPending = 0
	taskTabRunning = 1
	taskTabHistory = 2
)

// jobOutputCache accumulates incremental GetJobOutput pages for one job.
type jobOutputCache struct {
	ID            string
	Loaded        bool
	Status        string
	Terminal      bool
	NextOffset    int64
	AvailableFrom int64
	HasMore       bool
	Truncated     bool
	GapReset      bool
	Stdout        strings.Builder
	Stderr        strings.Builder
	Encoding      string
	LastError     string
}

func (o *jobOutputCache) reset() {
	o.Stdout.Reset()
	o.Stderr.Reset()
}

type toolAddForm struct {
	ID            string
	Preset        string // "" means custom executable (no preset)
	Executable    string
	SingleCommand bool
	TimeoutSecs   string
	Err           string
}

type mcpSecretRow struct {
	Name  string
	Ref   string
	Value string // write-only secret value, never persisted in app state after submit
}

type mcpAddForm struct {
	ID         string
	Transport  string // "stdio" | "http"
	Executable string
	ArgsText   string
	URL        string
	EnvRows    []mcpSecretRow
	HeaderRows []mcpSecretRow
	Err        string
}

func defaultToolForm() toolAddForm {
	return toolAddForm{Preset: "gh", ID: "gh"}
}

func defaultMCPForm() mcpAddForm {
	return mcpAddForm{Transport: "stdio"}
}

type App struct {
	svc   *bridge.Service
	theme *ui.Theme
	// initialFault is surfaced in the top fault banner when the service could
	// not be opened (bridge.Open error), even if no Service snapshot is available.
	initialFault string

	// mu guards busy/pendingToasts shared with background goroutines.
	mu            sync.Mutex
	busy          map[string]bool
	pendingToasts []string

	// ── UI state (owned by the UI thread) ──────────────────────────────
	page      string
	taskTab   int
	outputTab int

	selectedJobID  string
	selectedToolID string
	selectedMCPID  string

	taskListWidth float32
	toolListWidth float32
	mcpListWidth  float32

	taskListScrollRef ui.Handle
	toolListScrollRef ui.Handle

	// incremental output caches keyed by job ID
	jobOutputs map[string]*jobOutputCache

	// tool command tree lazy expansion state
	expandedGroups map[string]bool
	groupKids      map[string][]bridge.CommandInfo
	toolGroupErr   map[string]string

	// modal / form state
	toolModalOpen   bool
	toolForm        toolAddForm
	manualModalOpen bool
	manualToolID    string
	manualPath      string
	manualErr       string
	mcpModalOpen    bool
	mcpForm         mcpAddForm
	tokenModalOpen  bool
	oneTimeToken    string
	tokenModalTitle string
	tokenModalNote  string

	confirmKey string // inline destructive-action confirmation key

	// vp is the layout mode measured for the current frame.
	vp viewport

	// Onboarding guide: collapsed by default once jobs exist, unless the
	// user has explicitly expanded or collapsed it.
	guideCollapsed bool
	guideTouched   bool

	// Per-tool hard-deny detail card: folded by default in compact windows,
	// remembers an explicit user choice.
	hardDenyCollapsed map[string]bool

	workspaceInput string
	workspaceErr   string
	schemaPreview  string // "serverID|tool"
	auditFilter    string // "", "deny", "policy", "job", "auth"

	// chrome / process lifecycle
	lastTitle string
	chrome    chromeState
	quitting  bool
	quitApp   func()

	uiReady atomic.Bool
	win     *mygo.Window
	tray    *mygo.Tray

	trayArmItem     *mygo.MenuItem
	trayPendingItem *mygo.MenuItem
	trayRunningItem *mygo.MenuItem
	trayStrictItem  *mygo.MenuItem
}

// New builds the desktop application bound to a real bridge Service.
func New(svc *bridge.Service) *App {
	return NewWithFault(svc, "")
}

// NewWithFault builds the app and records the bridge.Open error as the initial
// fault so startup failures are shown in the top fault banner immediately.
func NewWithFault(svc *bridge.Service, initialFault string) *App {
	a := &App{
		svc:               svc,
		initialFault:      strings.TrimSpace(initialFault),
		theme:             buildAppTheme(),
		busy:              map[string]bool{},
		page:              pageTasks,
		taskTab:           taskTabPending,
		taskListWidth:     390,
		toolListWidth:     290,
		mcpListWidth:      300,
		jobOutputs:        map[string]*jobOutputCache{},
		expandedGroups:    map[string]bool{},
		groupKids:         map[string][]bridge.CommandInfo{},
		toolGroupErr:      map[string]string{},
		hardDenyCollapsed: map[string]bool{},
		toolForm:          defaultToolForm(),
		mcpForm:           defaultMCPForm(),
		quitApp:           func() { mygo.App.Quit() },
	}
	if svc != nil {
		svc.SetHooks(bridge.Hooks{
			OnChange:       a.handleChange,
			OnReview:       a.handleReview,
			OnJobDone:      a.handleJobDone,
			OnFault:        a.handleFault,
			OnPeerRejected: a.handlePeerRejected,
		})
	}
	return a
}

// snapshot resolves the service snapshot, falling back to the initial open
// fault when the service itself has no fault message (or is nil).
func (a *App) snapshot() bridge.Snapshot {
	var snap bridge.Snapshot
	if a.svc != nil {
		snap = a.svc.Snapshot()
	}
	if snap.Fault == "" && a.initialFault != "" {
		snap.Fault = a.initialFault
	}
	return snap
}

// Hooks run on arbitrary goroutines and are marshalled onto the UI thread.
// Per user feedback ("右下角的弹窗不要弹"), none of them raises an OS
// notification toast; tray tooltip/counters, window title and in-window toasts
// are the only cues.
func (a *App) handleChange() {
	a.post(func() {
		a.syncChrome()
		a.invalidateWindow()
	})
}

func (a *App) handleReview(job bridge.JobDTO) {
	_ = job
	a.post(func() {
		a.syncChrome()
		a.invalidateWindow()
	})
}

func (a *App) handleJobDone(job bridge.JobDTO) {
	_ = job
	a.post(func() {
		a.syncChrome()
		a.invalidateWindow()
	})
}

func (a *App) handleFault(msg string) {
	a.post(func() {
		a.pushToast("服务故障：" + msg)
		a.syncChrome()
		a.invalidateWindow()
	})
}

func (a *App) handlePeerRejected(msg string) {
	a.post(func() {
		a.pushToast("已拦截未授权连接：" + msg)
		a.syncChrome()
		a.invalidateWindow()
	})
}

// Run starts the MyGo event loop. It must be called from the main goroutine.
func (a *App) Run() error {
	defer func() {
		a.uiReady.Store(false)
		if a.svc != nil {
			a.svc.Stop()
		}
	}()
	go a.watchShutdown()

	// Keep the process alive in the system tray even when the window is hidden or closed.
	mygo.App.OnWindowAllClosed(func() {})

	mygo.App.WhenReady(func() {
		// From here on, callbacks from background goroutines are marshalled onto
		// the main thread; anything posted runs after this ready callback.
		a.uiReady.Store(true)
		a.setupTray()
		a.win = mygo.NewWindow(mygo.WindowOptions{
			Title:           "gemini-bridge",
			Width:           1360,
			Height:          860,
			MinWidth:        960,
			MinHeight:       600,
			BackgroundColor: "#090c12",
			Content:         ui.View(a.view),
		})
		a.win.OnClose(func(e *mygo.CloseEvent) {
			if a.quitting {
				return
			}
			if a.tray != nil {
				e.PreventDefault()
				a.win.Hide()
				return
			}
			a.requestQuit()
		})
		if a.svc != nil && a.svc.Snapshot().StartHidden && a.tray != nil {
			a.win.Hide()
		}
		a.syncChrome()
	})

	return mygo.App.Run()
}

// watchShutdown listens for shutdown requests coming from the admin pipe (gbctl stop).
func (a *App) watchShutdown() {
	if a.svc == nil {
		return
	}
	select {
	case <-a.svc.ShutdownCh():
		a.post(a.handleShutdownRequest)
	}
}

// handleShutdownRequest performs a graceful, idempotent shutdown.
func (a *App) handleShutdownRequest() {
	if a.quitting {
		return
	}
	a.quitting = true
	if a.svc != nil {
		a.svc.Stop()
	}
	if a.quitApp != nil {
		a.quitApp()
	}
}

func (a *App) requestQuit() { a.handleShutdownRequest() }

// post runs fn on the MyGo main thread. Before the event loop is ready (or in
// headless tests) it runs directly.
func (a *App) post(fn func()) {
	if !a.uiReady.Load() {
		fn()
		return
	}
	mygo.RunOnMain(fn)
}

func (a *App) invalidateWindow() {
	if a.win != nil {
		a.win.Invalidate()
	}
}

func (a *App) notifyUI() {
	a.post(func() {
		a.syncChrome()
		a.invalidateWindow()
	})
}

func (a *App) showWindow() {
	if a.win == nil {
		return
	}
	a.win.Show()
	a.win.Focus()
}

// chromeState is the quiet, non-intrusive status surface: window title, tray
// tooltip and tray menu labels/counts. It is computed purely from a snapshot
// so it can be tested without a window or tray.
type chromeState struct {
	Title          string
	Tooltip        string
	ArmLabel       string
	PendingLabel   string
	RunningLabel   string
	Armed          bool
	StrictChecked  bool
	RunningEnabled bool
}

func computeChrome(snap bridge.Snapshot) chromeState {
	state := "Armed"
	if snap.Paused {
		state = "Paused"
	}
	active := snap.Running + snap.Queued
	title := "gemini-bridge · " + state
	switch {
	case snap.Fault != "":
		title = "gemini-bridge · 故障"
	case snap.PendingReview > 0:
		title = fmt.Sprintf("gemini-bridge · %s · %d 待批", state, snap.PendingReview)
	case active > 0:
		title = fmt.Sprintf("gemini-bridge · %s · %d 运行中", state, active)
	}
	trayState := state
	if snap.Fault != "" {
		trayState = "故障"
	}
	armLabel := "Paused（已暂停）"
	if snap.Armed {
		armLabel = "Armed（已启用）"
	}
	return chromeState{
		Title:          title,
		Tooltip:        fmt.Sprintf("gemini-bridge · %s · %d 待批 · %d 运行中", trayState, snap.PendingReview, active),
		ArmLabel:       armLabel,
		PendingLabel:   fmt.Sprintf("待审批 (%d)", snap.PendingReview),
		RunningLabel:   fmt.Sprintf("运行中任务 (%d)", active),
		Armed:          snap.Armed,
		StrictChecked:  snap.Auth.Strict,
		RunningEnabled: active > 0,
	}
}

// syncChrome updates the window title and tray state from a fresh snapshot.
// It must run on the UI thread.
func (a *App) syncChrome() {
	if a.svc == nil {
		return
	}
	snap := a.svc.Snapshot()
	chrome := computeChrome(snap)
	a.chrome = chrome
	if a.win != nil && chrome.Title != a.lastTitle {
		a.lastTitle = chrome.Title
		a.win.SetTitle(chrome.Title)
	}
	if a.tray != nil {
		a.applyTrayChrome(snap, chrome)
	}
}

// ── Toasts / async busy tracking ────────────────────────────────────────

func (a *App) pushToast(msg string) {
	if strings.TrimSpace(msg) == "" {
		return
	}
	a.mu.Lock()
	a.pendingToasts = append(a.pendingToasts, msg)
	a.mu.Unlock()
	a.post(a.invalidateWindow)
}

func (a *App) takeToasts() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.pendingToasts) == 0 {
		return nil
	}
	out := a.pendingToasts
	a.pendingToasts = nil
	return out
}

func (a *App) isBusy(key string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.busy[key]
}

func (a *App) setBusy(key string, on bool) {
	a.mu.Lock()
	if on {
		a.busy[key] = true
	} else {
		delete(a.busy, key)
	}
	a.mu.Unlock()
	a.post(a.invalidateWindow)
}

// runAsync runs fn off the UI thread, tracks loading state under key, then
// delivers the result back on the UI thread.
func (a *App) runAsync(key string, fn func() error, onDone func(error)) {
	if a.isBusy(key) {
		return
	}
	a.setBusy(key, true)
	go func() {
		err := fn()
		a.post(func() {
			a.mu.Lock()
			delete(a.busy, key)
			a.mu.Unlock()
			if onDone != nil {
				onDone(err)
			}
			a.syncChrome()
			a.invalidateWindow()
		})
	}()
}

// ── Navigation & selection ──────────────────────────────────────────────

func (a *App) goPage(p string) {
	a.page = p
	a.confirmKey = ""
}

func (a *App) goTasks(tab int) {
	a.page = pageTasks
	a.taskTab = tab
	a.selectedJobID = ""
	a.confirmKey = ""
}

func (a *App) openJob(id string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	a.page = pageTasks
	a.selectedJobID = id
	if a.svc != nil {
		if job, err := a.svc.GetJob(id); err == nil {
			a.taskTab = jobTabForStatus(job.Status)
		} else {
			a.taskTab = taskTabHistory
		}
	}
	a.confirmKey = ""
}

func jobTabForStatus(status string) int {
	switch status {
	case bridge.StatusPendingReview:
		return taskTabPending
	case bridge.StatusQueued, bridge.StatusRunning:
		return taskTabRunning
	default:
		return taskTabHistory
	}
}

func jobDisplayName(job bridge.JobDTO) string {
	if job.Kind == "mcp" {
		name := job.Server
		if job.MCPTool != "" {
			if name != "" {
				name += " · "
			}
			name += job.MCPTool
		}
		if name == "" {
			name = "MCP"
		}
		return name
	}
	name := job.Tool
	if name == "" {
		name = "CLI"
	}
	if len(job.MatchedPath) > 0 {
		name += " " + strings.Join(job.MatchedPath, " ")
	}
	return name
}

// friendlyError translates sentinel bridge errors into user-facing copy.
func friendlyError(err error) string {
	if err == nil {
		return ""
	}
	switch {
	case errors.Is(err, bridge.ErrJobNotFound):
		return "任务不存在或结果已过期清理"
	case errors.Is(err, bridge.ErrInvalidState):
		return "任务状态已变化，请刷新后重试"
	case errors.Is(err, bridge.ErrJobConflict):
		return "任务 ID 冲突，请重试"
	case errors.Is(err, bridge.ErrUnauthorized):
		return "未授权操作"
	}
	return err.Error()
}

// ── Job actions (guarded against re-entry) ──────────────────────────────

func (a *App) approveJob(id string) {
	key := "job:approve:" + id
	if a.isBusy(key) {
		return
	}
	cur, err := a.svc.GetJob(id)
	if err != nil {
		a.pushToast("批准失败：" + friendlyError(err))
		return
	}
	if !cur.Approveable {
		a.pushToast("该任务当前不可批准（当前状态：" + jobStatusLabel(cur.Status) + "）")
		return
	}
	a.runAsync(key, func() error {
		_, err := a.svc.ApproveJob(id)
		return err
	}, func(err error) {
		if err != nil {
			a.pushToast("批准失败：" + friendlyError(err))
			return
		}
		a.pushToast("已批准任务 " + id)
	})
}

func (a *App) rejectJob(id string) {
	key := "job:reject:" + id
	if a.isBusy(key) {
		return
	}
	cur, err := a.svc.GetJob(id)
	if err != nil {
		a.pushToast("拒绝失败：" + friendlyError(err))
		return
	}
	if cur.Status != bridge.StatusPendingReview {
		a.pushToast("该任务当前不可拒绝（当前状态：" + jobStatusLabel(cur.Status) + "）")
		return
	}
	a.runAsync(key, func() error {
		_, err := a.svc.RejectJob(id)
		return err
	}, func(err error) {
		if err != nil {
			a.pushToast("拒绝失败：" + friendlyError(err))
			return
		}
		a.pushToast("已拒绝任务 " + id)
	})
}

func (a *App) cancelJob(id string) {
	key := "job:cancel:" + id
	if a.isBusy(key) {
		return
	}
	cur, err := a.svc.GetJob(id)
	if err != nil {
		a.pushToast("取消失败：" + friendlyError(err))
		return
	}
	if !cur.Cancellable {
		a.pushToast("该任务当前不可取消（当前状态：" + jobStatusLabel(cur.Status) + "）")
		return
	}
	a.runAsync(key, func() error {
		_, err := a.svc.CancelJob(id)
		return err
	}, func(err error) {
		if err != nil {
			a.pushToast("取消失败：" + friendlyError(err))
			return
		}
		a.pushToast("已取消任务 " + id)
	})
}

// cancelAllRunning cancels every cancellable queued/running job.
func (a *App) cancelAllRunning() {
	if a.svc == nil {
		return
	}
	if a.isBusy("jobs:cancel-all") {
		return
	}
	jobs := a.svc.ListJobs(200)
	ids := make([]string, 0, 8)
	for _, j := range jobs {
		if j.Cancellable && (j.Status == bridge.StatusRunning || j.Status == bridge.StatusQueued) {
			ids = append(ids, j.ID)
		}
	}
	if len(ids) == 0 {
		a.pushToast("当前没有可取消的运行中任务")
		return
	}
	a.confirmKey = ""
	a.runAsync("jobs:cancel-all", func() error {
		var firstErr error
		for _, id := range ids {
			if _, err := a.svc.CancelJob(id); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		return firstErr
	}, func(err error) {
		if err != nil {
			a.pushToast("批量取消部分失败：" + friendlyError(err))
		} else {
			a.pushToast(fmt.Sprintf("已取消 %d 个运行中任务", len(ids)))
		}
	})
}

// setArmed toggles the global Armed/Paused switch.
func (a *App) setArmed(armed bool) {
	if a.svc == nil {
		return
	}
	if err := a.svc.SetArmed(armed); err != nil {
		a.pushToast("切换 Armed/Paused 失败：" + err.Error())
		a.syncChrome()
		return
	}
	if armed {
		a.pushToast("网关已启用（Armed）")
	} else {
		a.pushToast("网关已暂停（Paused）")
	}
	a.syncChrome()
	a.invalidateWindow()
}

func (a *App) setStrict(strict bool) {
	if a.svc == nil {
		return
	}
	tok, _, err := a.svc.SetStrict(strict)
	if err != nil {
		a.pushToast("切换严格模式失败：" + err.Error())
		a.syncChrome()
		return
	}
	if strict {
		a.pushToast("严格模式已启用：凭证已轮换，gb.token 已移除")
	} else {
		a.pushToast("严格模式已关闭：gb.token 已重新部署")
	}
	if tok != "" {
		a.openTokenModal("严格模式已启用 · 新凭证（仅显示一次）", tok, "开启严格模式会轮换数据面凭证并移除 gb.token；调用方必须显式携带 -key 或设置 GEMINI_BRIDGE_TOKEN。关闭此窗口后无法再次查看完整凭证。")
		a.showWindow()
	}
	a.syncChrome()
	a.invalidateWindow()
}

func (a *App) rotateToken() {
	if a.svc == nil {
		return
	}
	tok, _, err := a.svc.RotateToken()
	if err != nil {
		a.pushToast("轮换凭证失败：" + err.Error())
		return
	}
	a.pushToast("凭证已轮换，旧凭证立即失效")
	a.openTokenModal("新凭证（仅显示一次）", tok, "请立即复制并更新调用方。关闭此窗口后无法再次查看完整凭证，常规界面只展示掩码。")
	a.syncChrome()
	a.invalidateWindow()
}

func (a *App) openTokenModal(title, token, note string) {
	a.tokenModalTitle = title
	a.oneTimeToken = token
	a.tokenModalNote = note
	a.tokenModalOpen = true
}

func (a *App) closeTokenModal() {
	a.tokenModalOpen = false
	a.oneTimeToken = ""
	a.tokenModalTitle = ""
	a.tokenModalNote = ""
}

// ── JSON / time helpers ─────────────────────────────────────────────────

func prettyJSON(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return string(raw)
	}
	out, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return string(raw)
	}
	return string(out)
}

func fmtTime(s string) string {
	if s == "" {
		return "—"
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.Local().Format("2006-01-02 15:04:05")
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.Local().Format("2006-01-02 15:04:05")
	}
	return s
}

func fmtTimeShort(s string) string {
	if s == "" {
		return ""
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.Local().Format("15:04:05")
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.Local().Format("15:04:05")
	}
	return s
}
