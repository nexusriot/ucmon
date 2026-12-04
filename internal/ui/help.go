package ui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// helpSections lists every key binding, grouped the way the tabs are.
// Kept as data so the help view and tests share one source of truth.
var helpSections = []struct {
	title string
	keys  [][2]string
}{
	{"Global", [][2]string{
		{"tab / → , shift+tab / ←", "next / previous tab"},
		{"1–9, 0", "jump to tab"},
		{"space", "pause sampling (alerts keep running)"},
		{"z", "expand a metric to a full-screen graph"},
		{"Z", "reset session peaks"},
		{"w", "write snapshot report"},
		{"?", "toggle this help"},
		{"ctrl+c", "quit"},
	}},
	{"Expanded graph (z)", [][2]string{
		{"← → / j k", "previous / next metric"},
		{"z / esc / q", "close"},
	}},
	{"CPU tab", [][2]string{
		{"g", "cycle cpufreq governor"},
	}},
	{"Processes tab", [][2]string{
		{"↑ ↓ pgup pgdn home end", "move cursor"},
		{"s", "cycle sort: CPU, MEM, I/O, PID, NAME"},
		{"t", "toggle tree view"},
		{"enter", "open process details"},
		{"k / K", "SIGTERM / SIGKILL (y confirms)"},
		{"/ then enter", "filter (name, pid, user, cmdline)"},
		{"ctrl+u", "clear filter"},
	}},
	{"Process details", [][2]string{
		{"+ / -", "renice ±1"},
		{"p / c", "SIGSTOP / SIGCONT"},
		{"k / K", "SIGTERM / SIGKILL"},
		{"esc / q / enter", "close"},
	}},
	{"Network tab", [][2]string{
		{"j / k", "select interface"},
		{"f", "cycle connection state filter"},
		{"/", "filter connections"},
	}},
	{"GPU tab", [][2]string{
		{"+ / -", "backlight brightness"},
	}},
	{"Alerts tab", [][2]string{
		{"m", "mute / unmute banner"},
		{"c", "clear alert log"},
	}},
	{"Kernel tab", [][2]string{
		{"↑ ↓ home end", "scroll; end resumes following"},
		{"l / f", "cycle level / category"},
		{"/ , ctrl+u", "search / clear search"},
		{"c", "clear the view"},
	}},
	{"Services tab", [][2]string{
		{"↑ ↓ / enter", "select / systemctl status"},
		{"S / X / R", "start / stop / restart"},
		{"f , /", "state filter / search"},
	}},
}

// helpContent renders the key reference as one column.
func helpContent() string {
	return strings.Join(helpBlocks(0), "\n")
}

// helpBlocks renders each section as a block of lines. The key column is as
// wide as the section's longest key, and with width > 0 a description that
// would run past it wraps onto indented continuation lines — truncating it
// lost the end of "pause sampling (alerts keep running)".
func helpBlocks(width int) []string {
	blocks := make([]string, 0, len(helpSections))
	for _, sec := range helpSections {
		keyW := 0
		for _, k := range sec.keys {
			keyW = max(keyW, lipgloss.Width(k[0]))
		}
		var b strings.Builder
		b.WriteString(titleStyle.Render(sec.title) + "\n")
		for _, k := range sec.keys {
			lead := "  " + padRight(k[0], keyW) + "  "
			descW := 0
			if width > 0 {
				descW = max(12, width-lipgloss.Width(lead))
			}
			for i, part := range wrapWords(k[1], descW) {
				if i == 0 {
					b.WriteString("  " + okStyle.Render(padRight(k[0], keyW)) + "  " + subtleStyle.Render(part) + "\n")
				} else {
					b.WriteString(strings.Repeat(" ", lipgloss.Width(lead)) + subtleStyle.Render(part) + "\n")
				}
			}
		}
		blocks = append(blocks, b.String())
	}
	return blocks
}

// wrapWords breaks s into lines of at most width runes at spaces (width 0:
// one line). A word longer than a whole line — "(CPU/MEM/I-O/PID/NAME)" in a
// narrow column — is split where it must be rather than cut off.
func wrapWords(s string, width int) []string {
	if width <= 0 || lipgloss.Width(s) <= width {
		return []string{s}
	}
	var words []string
	for _, w := range strings.Fields(s) {
		for r := []rune(w); ; {
			if len(r) <= width {
				words = append(words, string(r))
				break
			}
			words = append(words, string(r[:width]))
			r = r[width:]
		}
	}
	var out []string
	line := ""
	for _, w := range words {
		switch {
		case line == "":
			line = w
		case lipgloss.Width(line)+1+lipgloss.Width(w) <= width:
			line += " " + w
		default:
			out = append(out, line)
			line = w
		}
	}
	return append(out, line)
}

func (m Model) viewHelp() string {
	w := m.boxWidth()
	bodyH := m.bodyHeight()

	head := titleStyle.Render("Help — key bindings") + "  " +
		subtleStyle.Render("(esc or ? to close)")
	content := head + "\n\n" + helpContent()

	// Two (or, on a wide terminal, three) columns when the terminal is wide
	// but short (uConsole), split between sections so none is broken across
	// the columns.
	if strings.Count(content, "\n") > bodyH && w >= 100 {
		for n := 2; n <= 3; n++ {
			// The box's inner width is w-2; columns are 2 apart.
			colW := (w - 2 - 2*(n-1)) / n
			if n == 3 && colW < 40 {
				break
			}
			content = head + "\n\n" + columns(helpBlocks(colW), n, colW)
			if strings.Count(content, "\n") <= bodyH {
				break
			}
		}
	}

	return m.box(content)
}

// twoColumns places whole blocks side by side, splitting the list where the
// taller column is shortest.
func twoColumns(blocks []string, colW int) string { return columns(blocks, 2, colW) }

// columns lays whole blocks out in up to n columns, in order, choosing the
// split that makes the tallest column shortest: the smallest height at which
// filling each column greedily needs no more than n of them.
func columns(blocks []string, n, colW int) string {
	split := make([][]string, len(blocks))
	total := 0
	for i, bl := range blocks {
		split[i] = strings.Split(strings.TrimRight(bl, "\n"), "\n")
		total += len(split[i]) + 1
	}
	fill := func(h int) ([][]string, bool) {
		var cols [][]string
		var cur []string
		for _, lines := range split {
			need := len(lines)
			if len(cur) > 0 {
				need++ // the blank line between blocks
			}
			if len(cur) > 0 && len(cur)+need > h {
				cols = append(cols, cur)
				cur = nil
			}
			if len(cur) > 0 {
				cur = append(cur, "")
			}
			cur = append(cur, lines...)
		}
		if len(cur) > 0 {
			cols = append(cols, cur)
		}
		return cols, len(cols) <= n
	}
	var cols [][]string
	for h := 1; h <= total; h++ {
		if c, ok := fill(h); ok {
			cols = c
			break
		}
	}

	rows := 0
	for _, c := range cols {
		rows = max(rows, len(c))
	}
	var b strings.Builder
	for i := range rows {
		var line strings.Builder
		for j, c := range cols {
			cell := ""
			if i < len(c) {
				cell = ansiSafeTruncate(c[i], colW)
			}
			line.WriteString(cell)
			if j < len(cols)-1 {
				line.WriteString(strings.Repeat(" ", max(0, colW-lipgloss.Width(cell))+2))
			}
		}
		b.WriteString(strings.TrimRight(line.String(), " ") + "\n")
	}
	return b.String()
}
