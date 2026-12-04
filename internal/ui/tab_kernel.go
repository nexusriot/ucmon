package ui

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/nexusriot/ucmon/internal/probe"
)

// kernelTailCap bounds the lines the Kernel tab keeps. A Pi's ring holds a
// few thousand lines at most; a flood (a dying card logging an error per
// request) keeps the newest.
const kernelTailCap = 3000

// kernelState follows the kernel log: the alerts it raises (kernlog.go) and,
// on the Kernel tab, everything else it says.
type kernelState struct {
	kmsg    *probe.KmsgWatcher // nil unless FollowKernelLog opened it
	kmsgErr error              // why the log is not being followed
	klog    kernelLog

	krecs         []kernelLine // oldest first, at most kernelTailCap
	kseq          uint64       // highest sequence number held
	kernVP        viewport.Model
	kernSearch    textinput.Model
	kernSearching bool
	kernQuery     string
	kernLevel     int          // index into kernLevels
	kernCat       kernCategory // kcatAll shows every line
	kernFollow    bool         // keep the newest line in view
	kernDirty     bool         // lines arrived since the viewport was rendered
}

// kernelLine is a record with its category worked out once, on arrival.
type kernelLine struct {
	probe.KernelRecord
	cat kernCategory
}

func newKernelState() kernelState {
	return kernelState{
		kernVP:     viewport.New(0, 0),
		kernSearch: newSearchInput("search kernel log"),
		kernFollow: true,
	}
}

// kernLevels are the severity filters `l` cycles through: each shows the
// records at that syslog level or more severe.
var kernLevels = []struct {
	name string
	max  int
}{
	{"all", 7},
	{"info+", 6},
	{"warn+", 4},
	{"err+", 3},
}

// kernCategory groups kernel lines by what they are about on a handheld.
type kernCategory int

const (
	kcatAll kernCategory = iota
	kcatStorage
	kcatUSB
	kcatPower
	kcatThermal
	kcatNet
	numKernCats
	kcatOther = numKernCats // a line in no category; never a filter
)

func (c kernCategory) String() string {
	switch c {
	case kcatStorage:
		return "storage"
	case kcatUSB:
		return "usb"
	case kcatPower:
		return "power"
	case kcatThermal:
		return "thermal"
	case kcatNet:
		return "net"
	case kcatAll:
		return "all"
	}
	return ""
}

// kernCatRules classify a line by its text, first match winning: power
// before USB so "usb … over-current" is power, storage before USB so
// usb-storage attaching a disk is storage.
var kernCatRules = []struct {
	cat kernCategory
	re  *regexp.Regexp
}{
	{kcatPower, regexp.MustCompile(`(?i)under-?voltage|over-?current|\bvoltage\b|\baxp\d*|battery|power_supply|charger|\bregulator|\bpmic\b|brownout`)},
	{kcatThermal, regexp.MustCompile(`(?i)thermal|throttl|temperature|overheat|cooling|\bcpufreq\b|\bfan\b`)},
	{kcatStorage, regexp.MustCompile(`(?i)\bmmc\d|mmcblk|\bsd[a-z]+\d*\b|\bnvme|\bext[234]-fs|fat-fs|\bbtrfs|\bxfs\b|f2fs|i/o error|blk_update|\bscsi\b|\bata\d|usb-storage|\buas\b|\bsdhci`)},
	{kcatUSB, regexp.MustCompile(`(?i)\busb|xhci|ehci|ohci|dwc[23o]|\bhub\b|hid-generic|\binput:`)},
	{kcatNet, regexp.MustCompile(`(?i)\bwlan\d|\beth\d|\benp\d|\bwlp\d|brcmf|cfg80211|ieee80211|mac80211|\bwifi|bluetooth|\bbt\w*:|link (?:is )?(?:up|down)|\bwwan|cdc_|qmi_|\bipv6|\bnetfilter|r8169|mt76|\bath\d|\brtw|\bmwifiex`)},
}

func kernelCategoryOf(text string) kernCategory {
	for _, r := range kernCatRules {
		if r.re.MatchString(text) {
			return r.cat
		}
	}
	return kcatOther
}

// addKernelRecords appends new lines, skipping any already held: the backlog
// read at startup and the watcher's first drain can overlap by a line or two.
func (m *Model) addKernelRecords(recs []probe.KernelRecord) {
	if len(recs) == 0 {
		return
	}
	// The startup backlog can be ten thousand lines; only the newest
	// kernelTailCap survive, so only those are worth categorising.
	if len(recs) > kernelTailCap {
		recs = recs[len(recs)-kernelTailCap:]
	}
	for _, r := range recs {
		if r.Seq != 0 && r.Seq <= m.kseq {
			continue
		}
		m.kseq = max(m.kseq, r.Seq)
		r.Text = probe.Printable(r.Text)
		m.krecs = append(m.krecs, kernelLine{KernelRecord: r, cat: kernelCategoryOf(r.Text)})
	}
	if n := len(m.krecs); n > kernelTailCap {
		m.krecs = append(m.krecs[:0:0], m.krecs[n-kernelTailCap:]...)
	}
	m.kernDirty = true
	if m.activeTab == tabKernel {
		m.renderKernel()
	}
}

// kernelVisible reports whether a line passes the tab's filters.
func (m Model) kernelVisible(l kernelLine) bool {
	if l.Level > kernLevels[m.kernLevel].max {
		return false
	}
	if m.kernCat != kcatAll && l.cat != m.kernCat {
		return false
	}
	if m.kernQuery != "" && !strings.Contains(strings.ToLower(l.Text), strings.ToLower(m.kernQuery)) {
		return false
	}
	return true
}

// kernLevelLabel is the fixed-width severity column.
func kernLevelLabel(level int) string {
	return [...]string{"EMRG", "ALRT", "CRIT", "ERR", "WARN", "NOTE", "INFO", "DBG"}[level&7]
}

func kernLevelStyle(level int, s string) string {
	switch {
	case level <= 3:
		return errStyle.Render(s)
	case level == 4:
		return warnStyle.Render(s)
	case level == 7:
		return subtleStyle.Render(s)
	}
	return s
}

// kernStamp dates a line: the time for today's lines, the date for older
// ones (the ring reaches back to boot, which may be weeks ago).
func kernStamp(at, now time.Time) string {
	y1, m1, d1 := at.Date()
	y2, m2, d2 := now.Date()
	if y1 == y2 && m1 == m2 && d1 == d2 {
		return at.Format("15:04:05")
	}
	return at.Format("Jan 02 15:04")
}

// renderKernel rebuilds the viewport from the held lines.
func (m *Model) renderKernel() {
	w := m.kernVP.Width
	if w <= 0 {
		w = 80
	}
	now := time.Now()
	var b strings.Builder
	shown := 0
	for _, l := range m.krecs {
		if !m.kernelVisible(l) {
			continue
		}
		shown++
		row := fmt.Sprintf("%-12s %-4s %-7s %s", kernStamp(l.At, now), kernLevelLabel(l.Level), l.cat, l.Text)
		row = clampToWidthOneLine(row, w)
		if m.kernQuery != "" {
			row = highlightFold(row, m.kernQuery)
		}
		b.WriteString(kernLevelStyle(l.Level, row) + "\n")
	}
	if shown == 0 {
		switch {
		case len(m.krecs) == 0:
			b.WriteString(subtleStyle.Render("no kernel messages yet") + "\n")
		default:
			b.WriteString(subtleStyle.Render("no lines match the filter") + "\n")
		}
	}
	m.kernVP.SetContent(strings.TrimSuffix(b.String(), "\n"))
	if m.kernFollow {
		m.kernVP.GotoBottom()
	}
	m.kernDirty = false
}

// kernelCounts tallies the held lines by severity.
func (m Model) kernelCounts() (errs, warns int) {
	for _, l := range m.krecs {
		switch {
		case l.Level <= 3:
			errs++
		case l.Level == 4:
			warns++
		}
	}
	return errs, warns
}

// kernelUnavailable explains why there is no log to show, or is empty.
func (m Model) kernelUnavailable() string {
	switch {
	case m.kmsg != nil:
		return ""
	case !m.cfg.KernelLogEnabled:
		return "Kernel log following is disabled (kernel_log_enabled = false in config.toml)."
	case m.kmsgErr != nil:
		msg := "Kernel log unreadable: " + m.kmsgErr.Error()
		if errors.Is(m.kmsgErr, os.ErrPermission) {
			msg += " — kernel.dmesg_restrict is set; `ucmon doctor` prints the fix"
		}
		return msg
	}
	return "Not following the kernel log."
}

func (m Model) viewKernel() string {
	errs, warns := m.kernelCounts()
	status := subtleStyle.Render(fmt.Sprintf("%d lines", len(m.krecs)))
	if errs > 0 {
		status += "  " + errStyle.Render(fmt.Sprintf("%d err", errs))
	}
	if warns > 0 {
		status += "  " + warnStyle.Render(fmt.Sprintf("%d warn", warns))
	}
	if m.kmsg != nil {
		if m.kernFollow {
			status += "  " + okStyle.Render("● following")
		} else {
			status += "  " + subtleStyle.Render("scrolled back (end to follow)")
		}
	}
	title := titleStyle.Render("Kernel log") + "  " + status

	var filter string
	if m.kernSearching {
		filter = m.kernSearch.View()
	} else {
		filter = subtleStyle.Render(fmt.Sprintf("level: %s  category: %s", kernLevels[m.kernLevel].name, m.kernCat))
		if m.kernQuery != "" {
			filter += subtleStyle.Render("  search: ") + m.kernQuery
		}
	}
	if why := m.kernelUnavailable(); why != "" {
		filter = warnStyle.Render(why)
	}

	return m.box(title + "\n" + filter + "\n\n" + m.kernVP.View())
}

// kernelVPHeight leaves room for the title, filter line and a blank.
func (m Model) kernelVPHeight() int { return max(1, m.bodyHeight()-3) }

func (m *Model) kernelKey(key string) (tea.Cmd, bool) {
	switch key {
	case "l":
		m.kernLevel = (m.kernLevel + 1) % len(kernLevels)
	case "f":
		m.kernCat = (m.kernCat + 1) % numKernCats
	case "/":
		openSearch(&m.kernSearch, &m.kernSearching, m.kernQuery)
		return nil, true
	case "ctrl+u":
		m.kernQuery = ""
		m.kernSearch.SetValue("")
	case "c":
		m.krecs = nil
		m.setNotice(subtleStyle.Render("kernel log view cleared"))
	case "home", "g":
		m.kernFollow = false
		m.kernVP.GotoTop()
		return nil, true
	case "end", "G":
		m.kernFollow = true
		m.kernVP.GotoBottom()
		return nil, true
	default:
		return nil, false
	}
	m.renderKernel()
	return nil, true
}

func (m *Model) kernelSearchUpdate(msg tea.Msg) tea.Cmd {
	out, cmd := updateSearch(&m.kernSearch, &m.kernSearching, msg)
	if out == searchSubmitted {
		m.kernQuery = submittedQuery(m.kernSearch)
		m.renderKernel()
	}
	return cmd
}

// kernelScroll gives the viewport a scroll message; scrolling up stops
// following, and reaching the bottom again resumes it.
func (m *Model) kernelScroll(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	m.kernVP, cmd = m.kernVP.Update(msg)
	m.kernFollow = m.kernVP.AtBottom()
	return cmd
}
