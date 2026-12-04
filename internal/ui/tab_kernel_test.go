package ui

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/nexusriot/ucmon/internal/probe"
)

func krec(seq uint64, level int, text string) probe.KernelRecord {
	return probe.KernelRecord{Seq: seq, Level: level, At: time.Now(), Text: text}
}

func kernelTabModel(t *testing.T) Model {
	t.Helper()
	m := testModel()
	m, _ = press(t, m, key('9'))
	if m.activeTab != tabKernel {
		t.Fatalf("key 9 selected tab %v, want the Kernel tab", m.activeTab)
	}
	return m
}

func TestKernelCategories(t *testing.T) {
	for _, c := range []struct {
		text string
		want kernCategory
	}{
		{"mmcblk0: error -110 transferring data", kcatStorage},
		{"EXT4-fs error (device mmcblk0p2): ext4_find_entry", kcatStorage},
		{"usb 1-1.3: new high-speed USB device number 4 using dwc_otg", kcatUSB},
		{"usb-storage 1-1.3:1.0: USB Mass Storage device detected", kcatStorage},
		{"hwmon hwmon1: Undervoltage detected!", kcatPower},
		{"usb 1-1-port2: over-current condition", kcatPower},
		{"axp20x-battery: charging", kcatPower},
		{"cpu cpu0: thermal throttling", kcatThermal},
		{"brcmfmac: brcmf_cfg80211_set_power_mgmt: power save enabled", kcatNet},
		{"IPv6: ADDRCONF(NETDEV_CHANGE): wlan0: link becomes ready", kcatNet},
		{"Booting Linux on physical CPU 0x0", kcatOther},
	} {
		if got := kernelCategoryOf(c.text); got != c.want {
			t.Errorf("kernelCategoryOf(%q) = %v, want %v", c.text, got, c.want)
		}
	}
}

// The backlog read at startup and the watcher's first drain overlap; a line
// they share must appear once.
func TestKernelRecordsDedupeBySequence(t *testing.T) {
	m := kernelTabModel(t)
	m.addKernelRecords([]probe.KernelRecord{krec(1, 6, "one"), krec(2, 6, "two")})
	m.addKernelRecords([]probe.KernelRecord{krec(2, 6, "two"), krec(3, 6, "three")})
	if len(m.krecs) != 3 {
		t.Fatalf("held %d lines, want 3", len(m.krecs))
	}
	if got := strings.Count(ansiRE.ReplaceAllString(m.kernVP.View(), ""), "two"); got != 1 {
		t.Errorf(`"two" shown %d times, want once`, got)
	}
}

func TestKernelRecordsAreCapped(t *testing.T) {
	m := testModel()
	recs := make([]probe.KernelRecord, kernelTailCap+50)
	for i := range recs {
		recs[i] = krec(uint64(i+1), 6, fmt.Sprintf("line %d", i+1))
	}
	m.addKernelRecords(recs)
	if len(m.krecs) != kernelTailCap || m.krecs[0].Text != "line 51" {
		t.Fatalf("held %d lines starting %q; want the newest %d", len(m.krecs), m.krecs[0].Text, kernelTailCap)
	}
}

// Kernel text is attacker-influenced (a USB device names itself): escape
// sequences must not reach the terminal.
func TestKernelRecordsArePrintable(t *testing.T) {
	m := testModel()
	m.addKernelRecords([]probe.KernelRecord{krec(1, 6, "usb 1-1: Product: \x1b]52;c;evil\a")})
	if strings.ContainsAny(m.krecs[0].Text, "\x1b\a") {
		t.Errorf("control characters kept: %q", m.krecs[0].Text)
	}
}

func TestKernelFilters(t *testing.T) {
	m := kernelTabModel(t)
	m.addKernelRecords([]probe.KernelRecord{
		krec(1, 6, "usb 1-1: new device"),
		krec(2, 3, "mmcblk0: error -110"),
		krec(3, 4, "cpu0: thermal throttling"),
	})
	view := func() string { return ansiRE.ReplaceAllString(m.kernVP.View(), "") }

	// l: all → info+ → warn+ → err+
	for range 3 {
		m, _ = press(t, m, key('l'))
	}
	if v := view(); !strings.Contains(v, "mmcblk0") || strings.Contains(v, "thermal") || strings.Contains(v, "usb 1-1") {
		t.Errorf("err+ shows:\n%s", v)
	}
	m, _ = press(t, m, key('l')) // back to all

	m, _ = press(t, m, key('f')) // storage
	if v := view(); !strings.Contains(v, "mmcblk0") || strings.Contains(v, "usb 1-1") {
		t.Errorf("storage category shows:\n%s", v)
	}
	for range int(numKernCats) - 1 {
		m, _ = press(t, m, key('f'))
	}
	if m.kernCat != kcatAll {
		t.Fatalf("f did not cycle back to all: %v", m.kernCat)
	}

	// Digits typed into the search box are search text, not tab jumps.
	m, _ = press(t, m, key('/'))
	for _, r := range "1-1" {
		m, _ = press(t, m, key(r))
	}
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.activeTab != tabKernel || m.kernQuery != "1-1" {
		t.Fatalf("search: tab %v, query %q", m.activeTab, m.kernQuery)
	}
	if v := view(); !strings.Contains(v, "usb 1-1") || strings.Contains(v, "mmcblk0") {
		t.Errorf("search shows:\n%s", v)
	}
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyCtrlU})
	if m.kernQuery != "" || !strings.Contains(view(), "mmcblk0") {
		t.Error("ctrl+u did not clear the search")
	}
}

// Following keeps the newest line in view; scrolling back stops that until
// end is pressed.
func TestKernelFollow(t *testing.T) {
	m := kernelTabModel(t)
	var recs []probe.KernelRecord
	for i := range 200 {
		recs = append(recs, krec(uint64(i+1), 6, fmt.Sprintf("line %03d", i+1)))
	}
	m.addKernelRecords(recs)
	if !m.kernVP.AtBottom() || !strings.Contains(m.kernVP.View(), "line 200") {
		t.Fatal("not following the newest line")
	}

	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyPgUp})
	if m.kernFollow {
		t.Fatal("scrolling back did not stop following")
	}
	m.addKernelRecords([]probe.KernelRecord{krec(201, 6, "line 201")})
	if m.kernVP.AtBottom() {
		t.Error("a new line yanked the view back to the bottom while scrolled back")
	}

	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnd})
	m.addKernelRecords([]probe.KernelRecord{krec(202, 6, "line 202")})
	if !m.kernFollow || !strings.Contains(m.kernVP.View(), "line 202") {
		t.Error("end did not resume following")
	}
}

func TestKernelTabSaysWhyItIsEmpty(t *testing.T) {
	m := kernelTabModel(t)
	m.cfg.KernelLogEnabled = false
	if v := m.View(); !strings.Contains(v, "kernel_log_enabled = false") {
		t.Errorf("disabled log not explained:\n%s", v)
	}
	m.cfg.KernelLogEnabled = true
	m.kmsgErr = &os.PathError{Op: "open", Path: "/dev/kmsg", Err: os.ErrPermission}
	if v := m.View(); !strings.Contains(v, "dmesg_restrict") {
		t.Errorf("permission error not explained:\n%s", v)
	}
}

// After repeated read failures the tab keeps what it had and says why it
// stopped.
func TestKernelTabAfterTheWatcherGivesUp(t *testing.T) {
	m := kernelTabModel(t)
	m.kmsg = openEmptyKmsg(t)
	m.addKernelRecords([]probe.KernelRecord{krec(1, 6, "kept line")})
	readErr := errors.New("read /dev/kmsg: invalid argument")
	for range kmsgMaxErrors {
		next, _ := m.Update(kmsgMsg{err: readErr})
		m = next.(Model)
	}
	if m.kmsg != nil || m.kmsgErr == nil {
		t.Fatal("the watcher was not dropped")
	}
	v := m.View()
	if !strings.Contains(v, "kept line") || !strings.Contains(v, "stopped following") {
		t.Errorf("view after giving up:\n%s", v)
	}
}

// kmsgMsg records reach the tab through Update, alongside the events.
func TestKmsgMsgCarriesRecordsToTheTab(t *testing.T) {
	m := kernelTabModel(t)
	next, _ := m.Update(kmsgMsg{records: []probe.KernelRecord{krec(7, 4, "hello from the kernel")}})
	m = next.(Model)
	if !strings.Contains(m.View(), "hello from the kernel") {
		t.Error("record not shown")
	}
}
