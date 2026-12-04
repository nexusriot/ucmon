package ui

import (
	"fmt"
	"strings"

	"github.com/nexusriot/ucmon/internal/probe"
)

// memState is the Memory tab: RAM, swap and the OOM-kill counter.
type memState struct {
	memSnap  probe.MemSnapshot
	oom      oomTracker
	memHist  []float64 // RAM used %
	swapHist []float64 // swap used %
}

func (m *Model) applyMem(snap probe.MemSnapshot) {
	m.done(fetchMem)
	m.memSnap = snap
	m.memHist = append(m.memHist, m.memSnap.UsedPct)
	m.memHist = probe.ClampHistory(m.memHist, m.histLen())
	if m.memSnap.SwapTotal > 0 {
		m.swapHist = append(m.swapHist, m.memSnap.SwapUsedPct)
		m.swapHist = probe.ClampHistory(m.swapHist, m.histLen())
	}
	m.peaks.observeMem(m.memSnap.UsedPct)
	if m.memSnap.OOMKillsOK {
		m.oom.observe(m.memSnap.OOMKills, m.memSnap.TakenAt, m.eventWindow())
	}
}

// applyOOMCount is the paused-sampling stand-in for applyMem: only the OOM
// counter moves, so a kill during a pause still raises its alert.
func (m *Model) applyOOMCount(msg oomCountMsg) {
	m.done(fetchMem)
	if msg.ok {
		m.oom.observe(msg.n, msg.at, m.eventWindow())
	}
}

func (m Model) viewMem() string {
	w := m.boxWidth()

	var b strings.Builder
	b.WriteString(titleStyle.Render("Memory") + "\n\n")

	if m.memSnap.TakenAt.IsZero() {
		b.WriteString("Collecting memory data…\n")
		return m.box(b.String())
	}

	s := m.memSnap
	chartW := max(10, w-20)
	barW := min(40, chartW)

	memPeak := ""
	if m.peaks.memPct > 0 {
		memPeak = "  " + subtleStyle.Render(fmt.Sprintf("(peak %.1f%%)", m.peaks.memPct))
	}
	b.WriteString(titleStyle.Render("RAM") + "  " +
		fmt.Sprintf("%s used of %s", probe.HumanBytes(s.Used), probe.HumanBytes(s.Total)) + memPeak + "\n")
	b.WriteString(RenderBarWithLabel("", s.UsedPct, barW) + "\n")
	b.WriteString(SparkPct(m.memHist, min(chartW, 60)) + "\n\n")

	if psi := m.psiLine(m.psi.Mem, true); psi != "" {
		b.WriteString(titleStyle.Render("Pressure") + " " + psi + "\n\n")
	}

	b.WriteString(fmt.Sprintf("  %-12s %s\n", "Available", okStyle.Render(probe.HumanBytes(s.Available))))
	b.WriteString(fmt.Sprintf("  %-12s %s\n", "Free", probe.HumanBytes(s.Free)))
	b.WriteString(fmt.Sprintf("  %-12s %s\n", "Cached", probe.HumanBytes(s.Cached)))
	b.WriteString(fmt.Sprintf("  %-12s %s\n", "Buffers", probe.HumanBytes(s.Buffers)))
	if s.OOMKillsOK {
		oom := fmt.Sprintf("%d since boot", s.OOMKills)
		if m.oom.session > 0 {
			oom += errStyle.Render(fmt.Sprintf(" · %d this session", m.oom.session))
		}
		b.WriteString(fmt.Sprintf("  %-12s %s\n", "OOM kills", oom))
		if n := len(m.oom.victims); n > 0 {
			v := m.oom.victims[n-1]
			b.WriteString(fmt.Sprintf("  %-12s %s\n", "last killed",
				errStyle.Render(fmt.Sprintf("%s (pid %d) at %s", v.comm, v.pid, v.at.Format("15:04:05")))))
		}
	}
	b.WriteString("\n")

	b.WriteString(titleStyle.Render("Swap"))
	if s.SwapTotal == 0 {
		b.WriteString("  " + subtleStyle.Render("not configured") + "\n")
	} else {
		b.WriteString("  " + fmt.Sprintf("%s used of %s", probe.HumanBytes(s.SwapUsed), probe.HumanBytes(s.SwapTotal)) + "\n")
		b.WriteString(RenderBarWithLabel("", s.SwapUsedPct, barW) + "\n")
		b.WriteString(SparkPct(m.swapHist, min(chartW, 60)) + "\n")
	}

	return m.box(b.String())
}
