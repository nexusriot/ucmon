package ui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/nexusriot/ucmon/internal/probe"
)

// cpuState is the CPU/Temp tab: utilisation, temperatures and clocks.
type cpuState struct {
	cpuSampler *probe.CPUSampler
	cpuSnap    probe.CPUSnapshot
	cpuHist    []float64 // total CPU history
	tempHist   map[string][]float64
	coreHists  [][]float64
	freqHist   map[string][]float64 // cpufreq MHz per policy
}

func newCPUState() cpuState {
	return cpuState{
		cpuSampler: probe.NewCPUSampler(),
		tempHist:   map[string][]float64{},
		freqHist:   map[string][]float64{},
	}
}

func (m *Model) applyCPU(snap probe.CPUSnapshot) {
	m.done(fetchCPU)
	m.cpuSnap = snap
	m.cpuSnap.Temperatures = m.keepTemps(m.cpuSnap.Temperatures)
	m.err = nil

	m.cpuHist = append(m.cpuHist, m.cpuSnap.TotalPercent)
	m.cpuHist = probe.ClampHistory(m.cpuHist, m.histLen())

	// per-core history
	for len(m.coreHists) < len(m.cpuSnap.PerCorePercent) {
		m.coreHists = append(m.coreHists, nil)
	}
	for i, pct := range m.cpuSnap.PerCorePercent {
		m.coreHists[i] = append(m.coreHists[i], pct)
		m.coreHists[i] = probe.ClampHistory(m.coreHists[i], m.histLen())
	}

	// temp history
	for _, t := range m.cpuSnap.Temperatures {
		m.tempHist[t.Label] = append(m.tempHist[t.Label], t.Temp)
		m.tempHist[t.Label] = probe.ClampHistory(m.tempHist[t.Label], m.histLen())
	}

	// cpufreq history
	for _, f := range m.cpuSnap.Freqs {
		m.freqHist[f.Policy] = append(m.freqHist[f.Policy], f.CurMHz)
		m.freqHist[f.Policy] = probe.ClampHistory(m.freqHist[f.Policy], m.histLen())
	}

	m.peaks.observeCPU(m.cpuSnap.TotalPercent, m.cpuSnap.Temperatures)
}

func (m *Model) cpuKey(key string) (tea.Cmd, bool) {
	if key == "g" {
		m.cycleGovernor()
		return nil, true
	}
	return nil, false
}

// viewCPU draws the CPU tab, compacting it only as far as the frame needs.
// On a 16-core x86 host the full layout (a row per cpufreq policy, the core
// grid with sparklines) ran past 40 rows and the box clipped the
// temperatures — the half of the tab its name promises — without a trace.
func (m Model) viewCPU() string {
	var out string
	for level := range cpuCompactLevels {
		out = m.cpuBody(level)
		if strings.Count(out, "\n") <= m.bodyHeight() {
			break
		}
	}
	return m.box(out)
}

// cpuCompactLevels: 0 everything; 1 the frequency rows folded into one
// line; 2 also the per-core grid without sparklines, packed denser; 3 also
// the temperatures ahead of the per-core grid, so what is clipped is cores.
const cpuCompactLevels = 4

func (m Model) cpuBody(level int) string {
	w := m.boxWidth()

	var b strings.Builder

	if m.netSnap.Hostname != "" {
		b.WriteString(fmt.Sprintf("Host: %s  Uptime: %s\n",
			okStyle.Render(m.netSnap.Hostname),
			m.netSnap.Uptime.Truncate(time.Second)))
	}

	if m.cpuSnap.TakenAt.IsZero() {
		b.WriteString("Collecting CPU data…\n")
		return b.String()
	}

	b.WriteString(fmt.Sprintf("Time: %s\n\n", m.cpuSnap.TakenAt.Format("2006-01-02 15:04:05")))

	cpuColor := "42"
	if m.cpuSnap.TotalPercent >= 80 {
		cpuColor = "196"
	} else if m.cpuSnap.TotalPercent >= 50 {
		cpuColor = "214"
	}
	cpuStyle := lipgloss.NewStyle().Foreground(lipgloss.Color(cpuColor))

	chartW := max(10, w-20)
	peak := ""
	if m.peaks.cpuPct > 0 {
		peak = "  " + subtleStyle.Render(fmt.Sprintf("peak %.1f%%", m.peaks.cpuPct))
	}
	b.WriteString(titleStyle.Render("CPU Total") + " " + cpuStyle.Render(fmt.Sprintf("%.1f%%", m.cpuSnap.TotalPercent)) + peak + "\n")
	b.WriteString(RenderBarWithLabel("", m.cpuSnap.TotalPercent, min(40, chartW)) + "\n")
	b.WriteString(SparkPct(m.cpuHist, min(chartW, 60)) + "\n\n")

	// Load average (one-line summary; full detail on Power tab)
	if m.powerSnap.Load.CPUCount > 0 {
		la := m.powerSnap.Load
		lc := "42"
		if la.Load1 >= float64(la.CPUCount) {
			lc = "196"
		} else if la.Load1 >= float64(la.CPUCount)*0.7 {
			lc = "214"
		}
		lStyle := lipgloss.NewStyle().Foreground(lipgloss.Color(lc))
		b.WriteString(titleStyle.Render("Load") + " " +
			lStyle.Render(fmt.Sprintf("%.2f", la.Load1)) + " " +
			subtleStyle.Render(fmt.Sprintf("%.2f %.2f  (%d CPUs)", la.Load5, la.Load15, la.CPUCount)) + "\n\n")
	}

	// cpufreq: current clock, limits, and governor per policy
	if len(m.cpuSnap.Freqs) > 1 && level >= 1 {
		b.WriteString(titleStyle.Render("Frequency") + " " + freqSummary(m.cpuSnap.Freqs) + "\n\n")
	} else if len(m.cpuSnap.Freqs) > 0 {
		b.WriteString(titleStyle.Render("Frequency") + " " + subtleStyle.Render("(g cycles governor)") + "\n")
		for _, f := range m.cpuSnap.Freqs {
			gov := f.Governor
			if !f.Writable {
				gov += subtleStyle.Render(" (ro)")
			}
			spark := Spark(m.freqHist[f.Policy], min(24, chartW/3))
			line := fmt.Sprintf("  %-8s %s  %s  %s %s",
				f.Policy,
				okStyle.Render(fmt.Sprintf("%4.0f MHz", f.CurMHz)),
				subtleStyle.Render(fmt.Sprintf("(%.0f–%.0f)", f.MinMHz, f.MaxMHz)),
				titleStyle.Render(gov),
				spark)
			if f.CPUs != "" {
				line += "  " + subtleStyle.Render("cpus "+f.CPUs)
			}
			b.WriteString(line + "\n")
		}
		b.WriteString("\n")
	}

	if bd := m.cpuSnap.Breakdown; bd.Valid {
		b.WriteString(titleStyle.Render("Time") + " " + cpuBreakdownLine(bd) + "\n\n")
	}

	if psi := m.psiLine(m.psi.CPU, false); psi != "" {
		b.WriteString(titleStyle.Render("Pressure") + " " + psi + "\n\n")
	}

	perCore := func() {
		// Per-core (multi-column layout for many cores)
		if len(m.cpuSnap.PerCorePercent) > 0 {
			b.WriteString(titleStyle.Render("Per Core") + "\n")
			nCores := len(m.cpuSnap.PerCorePercent)

			labelW := 8 // "Core XX "
			if nCores >= 100 {
				labelW = 10
			}

			// Each column: "  " + label + bar + " " + spark
			sparkW := min(16, chartW/4)
			coreBarW := min(24, chartW/3)
			if level >= 2 {
				sparkW, coreBarW = 0, min(16, chartW/4)
			}
			colW := 2 + labelW + coreBarW + 1 + sparkW

			cols := max(1, w/colW)
			// Cap at 4 columns max for readability
			if cols > 4 {
				cols = 4
			}

			rows := (nCores + cols - 1) / cols

			for r := 0; r < rows; r++ {
				var line strings.Builder
				for c := 0; c < cols; c++ {
					i := c*rows + r
					if i >= nCores {
						break
					}
					pct := m.cpuSnap.PerCorePercent[i]
					label := fmt.Sprintf("Core %-*d", labelW-5, i)
					bar := RenderBarWithLabel("", pct, coreBarW)
					spark := ""
					if i < len(m.coreHists) && sparkW > 0 {
						spark = SparkPct(m.coreHists[i], sparkW)
					}
					line.WriteString(fmt.Sprintf("  %-*s%s %s", labelW, label, bar, spark))
				}
				b.WriteString(line.String() + "\n")
			}
			b.WriteString("\n")
		}
	}
	temperatures := func() {
		if len(m.cpuSnap.Temperatures) > 0 {
			tempPeak := ""
			if s := m.peaks.tempSummary(); s != "" {
				tempPeak = "  " + subtleStyle.Render("session peak "+s)
			}
			b.WriteString(titleStyle.Render("Temperatures") + tempPeak + "\n")
			tempChartW := min(30, chartW/2)
			for _, t := range m.cpuSnap.Temperatures {
				color := probe.TempColor(t.Temp)
				tStyle := lipgloss.NewStyle().Foreground(lipgloss.Color(color))
				label := trunc(t.Label, 20)
				tempBar := RenderBar(t.Temp, tempChartW, color)
				spark := ""
				if hist, ok := m.tempHist[t.Label]; ok {
					spark = Spark(hist, min(20, chartW/3))
				}
				b.WriteString(fmt.Sprintf("  %-20s %s %s %s\n",
					label,
					tStyle.Render(probe.FormatTemp(t.Temp)),
					tempBar,
					spark,
				))
			}
		} else {
			b.WriteString(subtleStyle.Render("No temperature sensors detected") + "\n")
		}
	}
	if level >= 3 {
		temperatures()
		b.WriteString("\n")
		perCore()
	} else {
		perCore()
		temperatures()
	}

	return b.String()
}

// freqSummary folds every cpufreq policy into one line: the spread of the
// current clocks, and the limits and governors when they agree.
func freqSummary(fs []probe.PolicyFreq) string {
	lo, hi := fs[0].CurMHz, fs[0].CurMHz
	limits, govs := map[string]bool{}, map[string]bool{}
	ro := false
	for _, f := range fs {
		lo, hi = min(lo, f.CurMHz), max(hi, f.CurMHz)
		limits[fmt.Sprintf("%.0f–%.0f", f.MinMHz, f.MaxMHz)] = true
		govs[f.Governor] = true
		ro = ro || !f.Writable
	}
	out := fmt.Sprintf("%d policies  ", len(fs)) + okStyle.Render(fmt.Sprintf("%.0f–%.0f MHz", lo, hi))
	if len(limits) == 1 {
		for l := range limits {
			out += "  " + subtleStyle.Render("("+l+")")
		}
	}
	if len(govs) == 1 {
		for g := range govs {
			out += "  " + titleStyle.Render(g)
		}
	} else {
		out += "  " + subtleStyle.Render(fmt.Sprintf("%d governors", len(govs)))
	}
	if ro {
		out += subtleStyle.Render(" (ro)")
	}
	return out + "  " + subtleStyle.Render("(g cycles governor)")
}

// cycleGovernor switches every cpufreq policy to the next available governor.
// Permission errors surface as a footer notice with the udev/root hint.
func (m *Model) cycleGovernor() {
	if len(m.cpuSnap.Freqs) == 0 {
		m.setNotice(subtleStyle.Render("no cpufreq policies detected"))
		return
	}
	first := m.cpuSnap.Freqs[0]
	if len(first.Available) < 2 {
		m.setNotice(subtleStyle.Render("no alternative governors available"))
		return
	}
	next := probe.NextGovernor(first.Governor, first.Available)
	for _, f := range m.cpuSnap.Freqs {
		if err := probe.SetGovernor(f.Policy, next); err != nil {
			m.setNotice(errStyle.Render("governor: " + err.Error()))
			return
		}
	}
	m.setNotice(okStyle.Render("governor → " + next))
	// Show the new governor now rather than sampling the CPU off-cadence: a
	// few-millisecond sample is a noisy 0%/100% that landed in the history,
	// the session peak and the alert conditions.
	for i := range m.cpuSnap.Freqs {
		m.cpuSnap.Freqs[i].Governor = next
	}
}

// cpuBreakdownLine renders where the interval's CPU time actually went.
// "80% busy" describes a box saturating its cores and a box parked in iowait
// behind a slow card identically; only the split tells them apart, and on
// these boards it is usually the card.
func cpuBreakdownLine(b probe.CPUBreakdown) string {
	part := func(label string, v float64, color string) string {
		if v < 0.5 {
			return ""
		}
		return lipgloss.NewStyle().Foreground(lipgloss.Color(color)).
			Render(fmt.Sprintf("%s %.0f%%", label, v))
	}

	var parts []string
	for _, c := range []struct {
		label, color string
		v            float64
	}{
		{"user", "42", b.User},
		{"sys", "45", b.System},
		{"nice", "245", b.Nice},
		{"iowait", "196", b.Iowait}, // the one worth noticing on an SD card
		{"irq", "214", b.IRQ},
		{"steal", "214", b.Steal},
	} {
		if p := part(c.label, c.v, c.color); p != "" {
			parts = append(parts, p)
		}
	}
	if len(parts) == 0 {
		return subtleStyle.Render("idle")
	}

	line := strings.Join(parts, "  ")
	// iowait is the finding, not a footnote: say so when it dominates.
	if b.Busiest == "iowait" && b.Iowait >= 10 {
		line += "  " + errStyle.Render("← blocked on I/O, not compute")
	}
	return line
}
