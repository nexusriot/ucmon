package ui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/nexusriot/ucmon/internal/probe"
)

// gpuState is the GPU tab: VideoCore readings and the backlight.
type gpuState struct {
	gpuSnap   probe.GPUInfo
	backlight probe.BacklightInfo
	sysNotice notice // transient backlight-set status
}

// applySys takes the vcgencmd/backlight/iw round. The iw half belongs to the
// Network tab, but it shares the fetch because both shell out.
func (m *Model) applySys(msg sysMsg) {
	m.done(fetchSys)
	m.gpuSnap = msg.gpu
	m.backlight = msg.backlight
	m.iwLinks = msg.iwLinks
	// The selected interface grows an SSID line once iw data lands, so
	// the connection viewport's budget has to move with it.
	m.netVP.Height = m.calcNetVPHeight()
}

func (m *Model) gpuKey(key string) (tea.Cmd, bool) {
	switch key {
	case "+", "=":
		return m.adjustBacklight(m.cfg.BacklightStep), true
	case "-", "_":
		return m.adjustBacklight(-m.cfg.BacklightStep), true
	}
	return nil, false
}

// setSysNotice shows a transient status line on the GPU tab.
func (m *Model) setSysNotice(s string) { m.sysNotice.set(s) }

// adjustBacklight nudges screen brightness by delta percent and refreshes the
// reading. Permission errors are surfaced in the status line, not fatal.
func (m *Model) adjustBacklight(delta int) tea.Cmd {
	if !m.backlight.Present {
		m.setSysNotice(subtleStyle.Render("no backlight device detected"))
		return nil
	}
	target := m.backlight.Percent + delta
	if target < 0 {
		target = 0
	}
	if target > 100 {
		target = 100
	}
	if err := probe.SetBacklightPercent(m.backlight.Device, target); err != nil {
		m.setSysNotice(errStyle.Render("brightness: " + err.Error()))
		return nil
	}
	m.backlight.Percent = target // optimistic; fetchSysCmd reconciles
	m.setSysNotice(okStyle.Render(fmt.Sprintf("brightness → %d%%", target)))
	return m.queueUser(fetchSys, m.fetchSysCmd)
}

func (m Model) viewGPU() string {
	w := m.boxWidth()
	chartW := max(10, w-20)

	var b strings.Builder
	b.WriteString(titleStyle.Render("GPU / VideoCore & Display") + "\n\n")

	b.WriteString(titleStyle.Render("Backlight") + "\n")
	if !m.backlight.Present {
		b.WriteString("  " + subtleStyle.Render("no backlight device under /sys/class/backlight") + "\n")
	} else {
		bl := m.backlight
		b.WriteString(fmt.Sprintf("  %s  %s  %s\n",
			subtleStyle.Render(bl.Device),
			okStyle.Render(fmt.Sprintf("%d%%", bl.Percent)),
			subtleStyle.Render(fmt.Sprintf("(%d / %d)", bl.Brightness, bl.Max)),
		))
		b.WriteString("  " + RenderBar(float64(bl.Percent), min(40, chartW), "42") + "\n")
		hint := subtleStyle.Render(fmt.Sprintf("  +/- to adjust (step %d%%)", m.cfg.BacklightStep))
		if !bl.Writable {
			hint = warnStyle.Render("  read-only (needs root or a udev rule to change)")
		}
		b.WriteString(hint + "\n")
	}
	if n := m.sysNotice.get(); n != "" {
		b.WriteString("  " + n + "\n")
	}
	b.WriteString("\n")

	b.WriteString(titleStyle.Render("VideoCore") + "\n")
	if !m.gpuSnap.Available {
		b.WriteString("  " + subtleStyle.Render("vcgencmd unavailable (not a Raspberry Pi / uConsole)") + "\n")
		return m.box(b.String())
	}

	g := m.gpuSnap
	if g.CoreTempC > 0 {
		tcol := probe.TempColor(g.CoreTempC)
		tStyle := lipgloss.NewStyle().Foreground(lipgloss.Color(tcol))
		b.WriteString("  " + subtleStyle.Render(padRight("Core temp", 12)) + " " +
			tStyle.Render(probe.FormatTemp(g.CoreTempC)) + "\n")
	}
	if g.CoreVolts > 0 {
		b.WriteString("  " + subtleStyle.Render(padRight("Core volts", 12)) + " " +
			fmt.Sprintf("%.4f V", g.CoreVolts) + "\n")
	}
	if g.MemARMMB > 0 || g.MemGPUMB > 0 {
		b.WriteString("  " + subtleStyle.Render(padRight("Mem split", 12)) + " " +
			fmt.Sprintf("CPU %dM  /  GPU %dM", g.MemARMMB, g.MemGPUMB) + "\n")
	}

	if len(g.Clocks) > 0 {
		b.WriteString("\n  " + titleStyle.Render("Clocks") + "\n")
		for _, c := range g.Clocks {
			b.WriteString(fmt.Sprintf("    %s %s\n",
				subtleStyle.Render(padRight(strings.ToUpper(c.Name), 6)),
				okStyle.Render(fmt.Sprintf("%.0f MHz", c.MHz)),
			))
		}
	}

	return m.box(b.String())
}
