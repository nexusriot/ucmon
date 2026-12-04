package ui

import (
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/nexusriot/ucmon/internal/probe"
)

type tickMsg time.Time

type cpuMsg probe.CPUSnapshot

type memMsg probe.MemSnapshot

// procMsg carries its own error rather than routing failures through errMsg,
// so the in-flight guard below always sees the fetch complete.
type procMsg struct {
	procs []probe.ProcInfo
	err   error
}

type diskMsg struct {
	disks []probe.DiskInfo
	ios   []probe.DiskIOInfo
}

type netMsg probe.NetSnapshot

type connMsg []probe.ConnInfo

type powerMsg probe.PowerSnapshot

type psiMsg probe.PSISnapshot

type latencyMsg []probe.PingResult

type sysMsg struct {
	gpu       probe.GPUInfo
	backlight probe.BacklightInfo
	iwLinks   map[string]probe.IWLink
}

type healthMsg struct {
	storage []probe.StorageHealth
	modem   probe.ModemInfo
}

// errMsg is a failed fetch. kind names the round so its in-flight guard
// clears on failure too; otherwise one error would stop that probe for good.
type errMsg struct {
	error
	kind fetchKind
}

func tickEvery(d time.Duration) tea.Cmd {
	return tea.Tick(d, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func fetchMemCmd() tea.Cmd {
	return func() tea.Msg {
		snap, err := probe.SampleMem()
		if err != nil {
			return errMsg{err, fetchMem}
		}
		return memMsg(snap)
	}
}

func fetchPowerCmd() tea.Cmd {
	return func() tea.Msg {
		snap, err := probe.SamplePower()
		if err != nil {
			return errMsg{err, fetchPower}
		}
		return powerMsg(snap)
	}
}

func fetchCPUCmd(s *probe.CPUSampler) tea.Cmd {
	return func() tea.Msg {
		snap, err := s.Sample()
		if err != nil {
			return errMsg{err, fetchCPU}
		}
		return cpuMsg(snap)
	}
}

// fetchProcsCmd lists processes. On a slow board a full /proc walk can outlast
// proc_interval, so callers dispatch it through queue.
func (m Model) fetchProcsCmd() tea.Cmd {
	sampler := m.procSampler
	return func() tea.Msg {
		procs, err := sampler.List()
		return procMsg{procs: procs, err: err}
	}
}

func (m Model) fetchDiskCmd() tea.Cmd {
	sampler := m.diskSampler
	return func() tea.Msg {
		disks, ios, err := sampler.Sample()
		if err != nil {
			return errMsg{err, fetchDisk}
		}
		return diskMsg{disks, ios}
	}
}

func fetchPSICmd() tea.Cmd {
	return func() tea.Msg {
		return psiMsg(probe.ReadPSI())
	}
}

// fetchLatencyCmd is nil when the latency monitor is disabled.
func (m Model) fetchLatencyCmd() tea.Cmd {
	sampler := m.latSampler
	if sampler == nil {
		return nil
	}
	return func() tea.Msg {
		return latencyMsg(sampler.Sample(1 * time.Second))
	}
}

func fetchNetCmd(s *probe.NetSampler) tea.Cmd {
	return func() tea.Msg {
		snap, err := s.Sample()
		if err != nil {
			return errMsg{err, fetchNet}
		}
		return netMsg(snap)
	}
}

// fetchConnsCmdFn matches queue's builder signature. The fetch carries no
// error path of its own: a failure yields an empty list rather than an errMsg,
// so the in-flight guard always sees the round complete.
func fetchConnsCmdFn() tea.Cmd { return fetchConnsCmd() }

func fetchConnsCmd() tea.Cmd {
	return func() tea.Msg {
		conns, err := probe.ListConnections()
		if err != nil {
			return connMsg(nil)
		}
		return connMsg(conns)
	}
}

// fetchSysCmd shells out ~10 times to vcgencmd plus once to iw per wireless
// interface, each with a 2s timeout, so it can exceed slow_interval on a CM4.
// Callers dispatch it through queue.
func (m Model) fetchSysCmd() tea.Cmd {
	dev := m.cfg.BacklightDevice
	cfg := m.cfg
	keep := func(iface string) bool { return !cfg.HideIface(iface) }
	return func() tea.Msg {
		return sysMsg{
			gpu:       probe.SampleGPU(),
			backlight: probe.ReadBacklight(dev),
			iwLinks:   probe.ReadIWLinks(keep),
		}
	}
}

// fetchHealthCmd reads storage wear and modem status. Both are cheap sysfs
// reads or a short-lived shell-out on the slow cadence, and both are absent
// on most hosts.
func (m Model) fetchHealthCmd() tea.Cmd {
	wantModem := m.cfg.ModemEnabled
	return func() tea.Msg {
		h := healthMsg{storage: probe.ReadStorageHealth()}
		if wantModem {
			h.modem = probe.ReadModem()
		}
		return h
	}
}

// onTick runs one heartbeat: it dispatches the sampling rounds that are due
// and steps the alert engine.
func (m *Model) onTick(now time.Time) tea.Cmd {
	m.now = now
	cmds := []tea.Cmd{tickEvery(m.fastInterval)}
	if m.paused {
		// Freeze every reading where it stands. The heartbeat keeps
		// running so the frame still redraws, and the event streams keep
		// flowing: an OOM kill or a kernel I/O error during a pause is
		// still an alert, and the log ring must not wrap unread.
		cmds = m.queue(cmds, fetchMem, fetchOOMCountCmd)
		cmds = m.queueKmsg(cmds)
	} else {
		m.tickCount++
		cmds = m.queue(cmds, fetchCPU, func() tea.Cmd { return fetchCPUCmd(m.cpuSampler) })
		cmds = m.queue(cmds, fetchMem, fetchMemCmd)
		cmds = m.queue(cmds, fetchPSI, fetchPSICmd)
		cmds = m.queue(cmds, fetchNet, func() tea.Cmd { return fetchNetCmd(m.netSampler) })
		cmds = m.queueKmsg(cmds)
		if m.tickCount%m.procEvery == 0 {
			cmds = m.queue(cmds, fetchProcs, m.fetchProcsCmd)
			cmds = m.queue(cmds, fetchLatency, m.fetchLatencyCmd)
			// The socket walk readlinks every /proc/<pid>/fd entry on the
			// host — strictly more work than the process walk beside it,
			// so it needs the same guard rather than a bare dispatch.
			cmds = m.queue(cmds, fetchConns, fetchConnsCmdFn)
			if m.detail != nil && !m.detail.gone {
				pid := m.detail.pid
				cmds = m.queue(cmds, fetchDetail, func() tea.Cmd { return fetchProcDetailCmd(pid) })
			}
		}
		if m.tickCount%m.slowEvery == 0 {
			cmds = m.queue(cmds, fetchDisk, m.fetchDiskCmd)
			cmds = m.queue(cmds, fetchPower, fetchPowerCmd)
			cmds = m.queue(cmds, fetchSys, m.fetchSysCmd)
			cmds = m.queue(cmds, fetchHealth, m.fetchHealthCmd)
		}
		if m.servicesDue() {
			cmds = m.queue(cmds, fetchServices, fetchServicesCmd)
		}
	}

	// Alerting runs whether or not sampling is paused. Pause freezes the
	// readings, which is what it is for; silencing the bell and the hook
	// at the same time would disarm the monitor at exactly the moment
	// someone stopped it to look at something worrying.
	if m.cfg.AlertsEnabled {
		events := m.alerts.update(m.currentAlertConds(), now)
		m.handleAlertEvents(events)
		if m.activeTab == tabAlerts {
			m.refreshAlerts()
		}
	}
	m.recordTrend(now)
	return tea.Batch(cmds...)
}

// queueKmsg drains the kernel log when it is being followed.
func (m *Model) queueKmsg(cmds []tea.Cmd) []tea.Cmd {
	if m.kmsg == nil {
		return cmds
	}
	w := m.kmsg
	return m.queue(cmds, fetchKmsg, func() tea.Cmd { return fetchKmsgCmd(w) })
}
