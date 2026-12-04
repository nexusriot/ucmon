package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/nexusriot/ucmon/internal/probe"
)

// powerState is the Power tab: battery, power draw and load average.
type powerState struct {
	powerSnap probe.PowerSnapshot
	battHist  []float64 // battery capacity %
	battWHist []float64 // signed battery power (negative = discharging)
	loadHist  []float64 // 1-min load average
}

func (m *Model) applyPower(snap probe.PowerSnapshot) {
	m.done(fetchPower)
	m.powerSnap = snap
	bat := m.powerSnap.Battery
	if bat.Present && bat.Capacity >= 0 {
		m.battHist = append(m.battHist, float64(bat.Capacity))
		m.battHist = probe.ClampHistory(m.battHist, m.histLen())
		m.peaks.observeBattery(bat.Capacity)
	}
	if bat.Present && bat.PowerW > 0 {
		w := bat.PowerW
		if bat.Status == "Discharging" {
			w = -w
		}
		m.battWHist = append(m.battWHist, w)
		m.battWHist = probe.ClampHistory(m.battWHist, m.histLen())
	}
	m.loadHist = append(m.loadHist, m.powerSnap.Load.Load1)
	m.loadHist = probe.ClampHistory(m.loadHist, m.histLen())
	m.peaks.observeLoad(m.powerSnap.Load.Load1)
}

func (m Model) viewPower() string {
	bodyH := m.bodyHeight()
	w := m.boxWidth()

	var b strings.Builder
	b.WriteString(titleStyle.Render("Power & System Health") + "\n")

	if m.powerSnap.TakenAt.IsZero() {
		b.WriteString("Collecting power data…\n")
		return m.box(b.String())
	}

	p := m.powerSnap
	chartW := max(10, w-20)
	// Sparklines are nice-to-have; drop them first when the screen is short
	// so the battery/throttle status lines always survive the height clip.
	roomy := bodyH >= 16

	if !p.Battery.Present {
		b.WriteString(titleStyle.Render("Battery ") + subtleStyle.Render("no battery detected") + "\n")
	} else {
		bat := p.Battery
		col := "42"
		if bat.Capacity >= 0 {
			switch {
			case bat.Capacity <= 15:
				col = "196"
			case bat.Capacity <= 35:
				col = "214"
			}
		}
		cStyle := lipgloss.NewStyle().Foreground(lipgloss.Color(col))
		capS := "n/a"
		if bat.Capacity >= 0 {
			capS = fmt.Sprintf("%d%%", bat.Capacity)
		}
		minS := ""
		if m.peaks.battMin >= 0 && m.peaks.battMin < 100 {
			minS = "  " + subtleStyle.Render(fmt.Sprintf("(session min %d%%)", m.peaks.battMin))
		}
		b.WriteString(fmt.Sprintf("%s %s  %s  %s%s\n",
			titleStyle.Render("Battery"),
			subtleStyle.Render(bat.Name),
			cStyle.Render(capS),
			statusStyled(bat.Status),
			minS))
		if bat.Capacity >= 0 {
			b.WriteString("  " + RenderBar(float64(bat.Capacity), min(40, chartW), col) + "\n")
			if roomy {
				b.WriteString("  " + SparkPct(m.battHist, min(chartW, 60)) + "\n")
			}
		}
		var det []string
		if bat.VoltageV > 0 {
			det = append(det, fmt.Sprintf("%.2f V", bat.VoltageV))
		}
		if bat.PowerW > 0 {
			verb := "draw"
			if bat.Status == "Charging" {
				verb = "charge"
			}
			det = append(det, fmt.Sprintf("%.2f W %s", bat.PowerW, verb))
		}
		if bat.TimeLeft > 0 {
			label := "to empty"
			if bat.Status == "Charging" {
				label = "to full"
			}
			det = append(det, fmt.Sprintf("%s %s", bat.TimeLeft.Truncate(time.Minute), label))
		}
		if bat.HealthPct > 0 {
			det = append(det, fmt.Sprintf("health %.0f%%", bat.HealthPct))
		}
		if bat.Technology != "" {
			det = append(det, bat.Technology)
		}
		if len(det) > 0 {
			b.WriteString("  " + subtleStyle.Render(strings.Join(det, "  •  ")) + "\n")
		}
		if roomy && len(m.battWHist) > 1 {
			b.WriteString("  " + subtleStyle.Render("power ") +
				Spark(m.battWHist, min(chartW-8, 52)) +
				subtleStyle.Render(" (− discharge / + charge)") + "\n")
		}
	}
	if p.ACKnown {
		ac := errStyle.Render("disconnected")
		if p.ACOnline {
			ac = okStyle.Render("connected")
		}
		b.WriteString("  " + subtleStyle.Render("AC power ") + ac + "\n")
	}
	b.WriteString("\n")

	la := p.Load
	loadColor := "42"
	if la.CPUCount > 0 {
		if la.Load1 >= float64(la.CPUCount) {
			loadColor = "196"
		} else if la.Load1 >= float64(la.CPUCount)*0.7 {
			loadColor = "214"
		}
	}
	lStyle := lipgloss.NewStyle().Foreground(lipgloss.Color(loadColor))
	loadPeak := ""
	if m.peaks.load1 > 0 {
		loadPeak = "  " + subtleStyle.Render(fmt.Sprintf("peak %.2f", m.peaks.load1))
	}
	b.WriteString(fmt.Sprintf("%s %s %s %s  %s%s\n",
		titleStyle.Render("Load"),
		lStyle.Render(fmt.Sprintf("%.2f", la.Load1)),
		subtleStyle.Render(fmt.Sprintf("%.2f", la.Load5)),
		subtleStyle.Render(fmt.Sprintf("%.2f", la.Load15)),
		subtleStyle.Render(fmt.Sprintf("(1/5/15m, %d CPUs)", la.CPUCount)),
		loadPeak,
	))
	if roomy {
		b.WriteString("  " + Spark(m.loadHist, min(chartW, 60)) + "\n")
	}
	b.WriteString("\n")

	t := p.Throttle
	if !t.Available {
		b.WriteString(titleStyle.Render("Throttle") + " " +
			subtleStyle.Render("vcgencmd unavailable (not a Raspberry Pi)") + "\n")
	} else {
		b.WriteString(titleStyle.Render("Throttle / Under-voltage") + " " +
			subtleStyle.Render(fmt.Sprintf("(raw 0x%X)", t.Raw)) + "\n")
		flag := func(now, ever bool, label string) string {
			switch {
			case now:
				return errStyle.Render("● " + label + " (now)")
			case ever:
				return warnStyle.Render("◐ " + label + " (since boot)")
			default:
				return okStyle.Render("○ " + label + " OK")
			}
		}
		b.WriteString("  " + flag(t.UnderVoltageNow, t.UnderVoltageOccurred, "Under-voltage") + "\n")
		b.WriteString("  " + flag(t.FreqCappedNow, t.FreqCappedOccurred, "ARM freq capped") + "\n")
		b.WriteString("  " + flag(t.ThrottledNow, t.ThrottledOccurred, "Throttled") + "\n")
		b.WriteString("  " + flag(t.SoftTempLimitNow, t.SoftTempLimitOccurred, "Soft temp limit") + "\n")
	}
	// The kernel catches dips shorter than vcgencmd's sampling, and on
	// boards without vcgencmd it is the only under-voltage source there is.
	if s := m.klog.underVoltageSummary(); s != "" {
		b.WriteString(warnStyle.Render("⚠ "+s) + "\n")
	}

	return m.box(b.String())
}

func statusStyled(s string) string {
	switch s {
	case "Charging", "Full":
		return okStyle.Render(s)
	case "Discharging":
		return warnStyle.Render(s)
	case "":
		return subtleStyle.Render("Unknown")
	default:
		return subtleStyle.Render(s)
	}
}
