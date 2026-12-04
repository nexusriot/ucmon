package ui

import (
	"fmt"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/nexusriot/ucmon/internal/config"
	"github.com/nexusriot/ucmon/internal/probe"
)

// The package is laid out by concern:
//
//	model.go     Model, its construction, Update dispatch and the frame (View)
//	tabs.go      the tab registry: order, names, header, footer hints
//	keys.go      key routing: overlays, global keys, search boxes, viewports
//	fetch.go     message types, sampling commands and the tick schedule
//	tab_*.go     one file per tab: its state struct, message handlers, keys
//	             and rendering
//
// Each tab's state is a struct embedded in Model, so its fields are promoted
// (m.procsVP, m.netSnap) while the declaration lives next to the code that
// uses it.

const version = "0.13.0"

// Version reports the ucmon release for the --version flag.
func Version() string { return version }

const (
	headerH = 1
	footerH = 1
)

// A tab frame costs headerH + footerH + 2 rows of box border before any
// content, so below minHeight there is nothing left to draw and the frame
// would overflow the terminal — which makes Bubble Tea's alt-screen renderer
// blank the display. minWidth is where the box stops soft-wrapping into the
// same overflow. Smaller than either and ucmon says so instead.
const (
	minWidth  = 30
	minHeight = 6
)

// histLen is the configured sparkline ring length. The fallback matters:
// ClampHistory(s, 0) truncates to nothing, so a Model built without a
// sanitized config would silently keep no history at all.
func (m Model) histLen() int {
	if m.cfg.HistoryLen > 0 {
		return m.cfg.HistoryLen
	}
	return defaultHistoryLen
}

// defaultHistoryLen is the fallback sparkline ring length.
const defaultHistoryLen = 200

// Model is the Bubble Tea model behind the TUI, the --once report and the
// exporter. The fields declared here are shared by every tab; each tab's own
// state is one of the embedded structs.
type Model struct {
	w, h int

	cfg          config.Config
	fastInterval time.Duration
	procEvery    int // base ticks between process/conn refreshes
	slowEvery    int // base ticks between disk/power/gpu refreshes

	activeTab tab
	err       error

	paused   bool // space: sampling suspended, ticker keeps running
	showHelp bool // ?: key-binding overlay
	peaks    sessionPeaks
	psi      probe.PSISnapshot // drawn on the CPU, Memory and Disk tabs
	now      time.Time         // the latest tick: what event alerts expire against

	trends     trendTracker // rate-of-change history behind the predictive alerts
	zoom       *zoomState   // non-nil while a metric is expanded full-screen
	started    time.Time
	peaksReset time.Time
	restored   bool   // sparkline history came from a previous session
	notice     notice // transient global status (e.g. snapshot written)

	// Sampling-lateness tracking. inFlight is raised when a slow fetch is
	// dispatched and lowered by its reply, so a board that cannot keep up
	// samples less often instead of accumulating goroutines and forks;
	// behindSkips counts the dispatches that were consequently skipped.
	inFlight    [numFetchKinds]bool
	behindSkips [numFetchKinds]int
	behindAt    time.Time // last skipped dispatch

	tickCount int

	cpuState    // tab_cpu.go
	memState    // tab_mem.go
	procState   // tab_procs.go
	diskState   // tab_disk.go
	netState    // tab_net.go
	powerState  // tab_power.go
	gpuState    // tab_gpu.go
	alertsState // tab_alerts.go
	kernelState // tab_kernel.go
	svcState    // tab_services.go
}

func NewModel(cfg config.Config) Model {
	cfg.Sanitize()
	calibrateTemps(&cfg)
	probe.SetTempThresholds(cfg.TempWarn, cfg.TempHot, cfg.TempCrit)

	procEvery := int((cfg.ProcInterval + cfg.FastInterval/2) / cfg.FastInterval)
	slowEvery := int((cfg.SlowInterval + cfg.FastInterval/2) / cfg.FastInterval)
	if procEvery < 1 {
		procEvery = 1
	}
	if slowEvery < 1 {
		slowEvery = 1
	}

	m := Model{
		cfg:          cfg,
		fastInterval: cfg.FastInterval,
		procEvery:    procEvery,
		slowEvery:    slowEvery,
		activeTab:    tabFromName(cfg.StartTab),
		peaks:        newSessionPeaks(),
		trends:       newTrendTracker(),
		started:      time.Now(),

		cpuState:    newCPUState(),
		procState:   newProcState(),
		diskState:   newDiskState(),
		netState:    newNetState(cfg),
		alertsState: newAlertsState(cfg),
		kernelState: newKernelState(),
		svcState:    newSvcState(),
	}

	// A misspelled key is indistinguishable from one that had no effect, so
	// say so once at startup; the notice expires like any other.
	if n := unknownKeysNotice(cfg); n != "" {
		m.notice.set(warnStyle.Render(n))
	}
	return m
}

// calibrateTemps seeds the temperature thresholds from the board's own
// thermal trip points when the config named none.
//
// The built-in 50/65/80 was chosen for a Raspberry Pi, whose firmware starts
// throttling at 80 °C, and it travels badly: a laptop that declares a 109 °C
// critical trip shows red nearly 30 °C before its hardware considers anything
// wrong, and a board that throttles at 70 °C would never show red at all. The
// kernel already publishes the right numbers next to the sensors ucmon reads.
func calibrateTemps(cfg *config.Config) {
	if cfg.TempExplicit || !cfg.TempFromTripPoints {
		return
	}
	tp, ok := probe.ReadTripPoints()
	if !ok {
		return
	}
	warn, hot, crit, ok := probe.TripThresholds(tp)
	if !ok {
		return
	}
	cfg.TempWarn, cfg.TempHot, cfg.TempCrit = warn, hot, crit
	cfg.Sanitize()
}

// Init primes every reading once. It cannot raise the in-flight guards —
// Bubble Tea's Init returns a command, not a model — but the first guarded
// tick dispatch is proc_interval/slow_interval away, so these have already
// landed in practice.
func (m Model) Init() tea.Cmd {
	cmds := []tea.Cmd{
		fetchCPUCmd(m.cpuSampler),
		fetchMemCmd(),
		m.fetchProcsCmd(),
		m.fetchDiskCmd(),
		fetchNetCmd(m.netSampler),
		fetchConnsCmd(),
		fetchPowerCmd(),
		fetchPSICmd(),
		m.fetchSysCmd(),
		m.fetchHealthCmd(),
		tickEvery(m.fastInterval),
	}
	if cmd := m.fetchLatencyCmd(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if m.cfg.ServicesEnabled {
		cmds = append(cmds, fetchServicesCmd())
	}
	return tea.Batch(cmds...)
}

// bodyHeight is the content height of a tab's box. The total rendered frame
// is bodyHeight + 2 (box border) + headerH + footerH, which must never exceed
// m.h or Bubble Tea's alt-screen renderer blanks the screen on short displays.
func (m Model) bodyHeight() int {
	bh := m.h - headerH - footerH - 2
	if bh < 1 {
		bh = 1
	}
	return bh
}

// boxWidth is the width passed to boxStyle; the rendered block is 2 columns
// wider than this because the border sits outside it.
func (m Model) boxWidth() int { return min(m.w-2, 140) }

// box frames a tab body. The content is hard-clipped to the box's inner width
// as well as to bodyHeight: lipgloss soft-wraps any over-wide line, and each
// wrap adds a physical row that the height budget never accounted for, so the
// frame outgrows the terminal and Bubble Tea's alt-screen renderer blanks the
// display.
func (m Model) box(content string) string {
	w := m.boxWidth()
	bodyH := m.bodyHeight()
	content = hardClipLinesToWidth(content, max(1, w-2))
	return boxStyle.Width(w).Height(bodyH).Render(clipHeight(content, bodyH))
}

// Update routes a message to its handler. Sampling replies are applied by the
// tab that owns the reading (tab_*.go); keys go through keys.go.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.resize(msg.Width, msg.Height)
		return m, nil
	case tickMsg:
		return m, m.onTick(time.Time(msg))
	case tea.KeyMsg:
		return m, m.handleKey(msg)

	case cpuMsg:
		m.applyCPU(probe.CPUSnapshot(msg))
	case memMsg:
		m.applyMem(probe.MemSnapshot(msg))
	case oomCountMsg:
		m.applyOOMCount(msg)
	case powerMsg:
		m.applyPower(probe.PowerSnapshot(msg))
	case psiMsg:
		m.done(fetchPSI)
		m.psi = probe.PSISnapshot(msg)
	case latencyMsg:
		m.applyLatency(msg)
	case procDetailMsg:
		m.done(fetchDetail)
		if m.detail != nil && msg.pid == m.detail.pid {
			m.detail.apply(msg)
		}
	case procMsg:
		m.applyProcs(msg)
	case diskMsg:
		m.applyDisk(msg)
	case netMsg:
		m.applyNet(probe.NetSnapshot(msg))
	case connMsg:
		m.applyConns(msg)
	case sysMsg:
		m.applySys(msg)
	case healthMsg:
		m.applyHealth(msg)
	case kmsgMsg:
		m.handleKmsg(msg)
	case servicesMsg:
		m.applyServices(probe.ServicesSnapshot(msg))
	case svcActionMsg:
		return m, m.applySvcAction(msg)
	case svcStatusMsg:
		m.applySvcStatus(msg)
	case errorNoticeMsg:
		m.setNotice(errStyle.Render(msg.err.Error()))
	case errMsg:
		m.done(msg.kind)
		m.err = msg.error
	default:
		// Mouse events and anything else a tab's viewport understands.
		return m, m.routeToTab(msg)
	}
	return m, nil
}

// resize lays every viewport out for a new terminal size.
func (m *Model) resize(w, h int) {
	m.w, m.h = w, h
	bodyH := m.bodyHeight()
	vpW := max(10, m.boxWidth()-2)

	m.procsVP.Width = vpW
	// 7 fixed lines above the viewport: status + detail + blank +
	// (title, blank, colhdr, sep). Keep total == bodyH so the box
	// neither pads nor overflows.
	m.procsVP.Height = max(1, bodyH-7)
	m.netVP.Width = vpW
	m.netVP.Height = m.calcNetVPHeight()

	// Alerts viewport: title + blank are the 2 fixed lines above the
	// scrolling active+log content; keep total within the box body.
	m.alertsVP.Width = vpW
	m.alertsVP.Height = max(1, bodyH-2)

	m.kernVP.Width = vpW
	m.kernVP.Height = m.kernelVPHeight()
	m.svcVP.Width = vpW
	m.svcVP.Height = m.svcVPHeight()
	if m.svcStatus != nil {
		m.svcStatus.vp.Width, m.svcStatus.vp.Height = vpW, max(1, bodyH-2)
	}
	m.kernDirty = true
	if m.activeTab == tabKernel {
		m.renderKernel()
	}
	m.renderServices()

	m.netHeader = m.buildNetHeader()
	m.refreshProcsFollow()
	m.refreshAlerts()
	// The rows carry the same column widths as the header, so rebuilding
	// one without the other left the connection table misaligned until
	// the next socket walk — up to proc_interval after the resize.
	m.rerenderNet()
}

// viewTooSmall replaces the whole frame on a terminal that cannot hold one.
// It is a single line so it fits any height down to one row, and is emitted
// before the first WindowSizeMsg arrives (when the size is still 0×0).
func (m Model) viewTooSmall() string {
	if m.w < 1 || m.h < 1 {
		return ""
	}
	msg := fmt.Sprintf("terminal too small: need %d×%d, have %d×%d",
		minWidth, minHeight, m.w, m.h)
	if m.w < len(msg) {
		msg = fmt.Sprintf("need %d×%d", minWidth, minHeight)
	}
	return clampToWidthOneLine(warnStyle.Render(msg), m.w)
}

// setNotice shows a transient status line in the footer.
func (m *Model) setNotice(s string) { m.notice.set(s) }

// writeSnapshot exports a report and says where it went (or why it did not).
func (m *Model) writeSnapshot() {
	if path, err := m.exportSnapshot(); err != nil {
		m.setNotice(errStyle.Render("snapshot failed: " + err.Error()))
	} else {
		m.setNotice(okStyle.Render("snapshot written: " + path))
	}
}

func (m Model) View() string {
	if m.w < minWidth || m.h < minHeight {
		return m.viewTooSmall()
	}

	var body string
	switch {
	case m.showHelp:
		body = m.viewHelp()
	case m.zoom != nil:
		body = m.viewZoom()
	case m.detail != nil && m.activeTab == tabProc:
		body = m.viewProcDetail()
	default:
		body = m.viewTab()
	}

	footer := subtleStyle.Render(m.footerKeys())
	// Transient notices and the alert banner take priority over the key hints;
	// a hard error still trumps everything.
	if n := m.notice.get(); n != "" {
		footer = n
	} else if banner := m.alertBanner(); banner != "" {
		footer = banner
	}
	if m.err != nil {
		footer = errStyle.Render("Error: " + m.err.Error())
	}

	footer = clampToWidthOneLine(footer, m.w)
	footer = lipgloss.NewStyle().Width(m.w).Render(footer)

	return lipgloss.JoinVertical(lipgloss.Left, m.renderHeader(), body, footer) + "\x1b[0m"
}
