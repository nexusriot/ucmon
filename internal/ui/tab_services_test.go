package ui

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/nexusriot/ucmon/internal/probe"
)

func svcSnap(units ...probe.ServiceUnit) probe.ServicesSnapshot {
	return probe.ServicesSnapshot{Available: true, Units: units, TakenAt: time.Now()}
}

func unit(name, active, sub string) probe.ServiceUnit {
	return probe.ServiceUnit{Name: name + ".service", Load: "loaded", Active: active, Sub: sub, Description: name + " daemon"}
}

func servicesTabModel(t *testing.T, snap probe.ServicesSnapshot) Model {
	t.Helper()
	m := testModel()
	next, _ := m.Update(servicesMsg(snap))
	m = next.(Model)
	m, _ = press(t, m, key('0'))
	if m.activeTab != tabServices {
		t.Fatalf("key 0 selected tab %v, want the Services tab", m.activeTab)
	}
	return m
}

func TestServicesListFilterAndCursor(t *testing.T) {
	m := servicesTabModel(t, svcSnap(
		unit("bad", "failed", "failed"),
		unit("cron", "active", "running"),
		unit("ssh", "active", "running"),
		unit("old", "inactive", "dead"),
	))
	v := m.View()
	for _, want := range []string{"Services", "4 units", "1 failed", "bad", "ssh", "old"} {
		if !strings.Contains(v, want) {
			t.Errorf("view lacks %q:\n%s", want, v)
		}
	}
	if !strings.Contains(m.renderHeader(), "Services(1!)") {
		t.Errorf("tab label does not flag the failure: %q", m.renderHeader())
	}

	// The cursor stays on its unit when a refresh re-orders the list.
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyDown})
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyDown})
	if u, _ := m.selectedService(); u.Name != "ssh.service" {
		t.Fatalf("cursor on %q, want ssh", u.Name)
	}
	next, _ := m.Update(servicesMsg(svcSnap(
		unit("cron", "active", "running"),
		unit("ssh", "active", "running"),
	)))
	m = next.(Model)
	if u, _ := m.selectedService(); u.Name != "ssh.service" {
		t.Errorf("after a refresh the cursor is on %q, want ssh", u.Name)
	}

	// f: all → failed → active → inactive
	next, _ = m.Update(servicesMsg(svcSnap(unit("bad", "failed", "failed"), unit("ssh", "active", "running"))))
	m = next.(Model)
	m, _ = press(t, m, key('f'))
	if len(m.svcView) != 1 || m.svcView[0].Name != "bad.service" {
		t.Errorf("failed filter shows %v", m.svcView)
	}
	m, _ = press(t, m, key('f'))
	if len(m.svcView) != 1 || m.svcView[0].Name != "ssh.service" {
		t.Errorf("active filter shows %v", m.svcView)
	}
}

func TestServicesSearch(t *testing.T) {
	m := servicesTabModel(t, svcSnap(unit("cron", "active", "running"), unit("ssh", "active", "running")))
	m, _ = press(t, m, key('/'))
	for _, r := range "ss" {
		m, _ = press(t, m, key(r))
	}
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.svcQuery != "ss" || len(m.svcView) != 1 || m.svcView[0].Name != "ssh.service" {
		t.Fatalf("search: query %q, view %v", m.svcQuery, m.svcView)
	}
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyCtrlU})
	if len(m.svcView) != 2 {
		t.Errorf("ctrl+u left %d units", len(m.svcView))
	}
}

// An action needs a y; anything else cancels without running systemctl.
func TestServiceActionConfirmation(t *testing.T) {
	m := servicesTabModel(t, svcSnap(unit("ssh", "active", "running")))

	m, _ = press(t, m, key('R'))
	if m.svcPrompt == nil || m.svcPrompt.verb != "restart" || m.svcPrompt.unit != "ssh.service" {
		t.Fatalf("prompt = %+v", m.svcPrompt)
	}
	if !strings.Contains(m.View(), "restart ssh.service? y/N") {
		t.Error("prompt not shown")
	}
	m, cmd := press(t, m, key('n'))
	if m.svcPrompt != nil || cmd != nil || m.svcBusy != "" {
		t.Fatal("n did not cancel cleanly")
	}

	// The prompt owns the keyboard: a digit cancels it rather than switch
	// tabs.
	m, _ = press(t, m, key('X'))
	m, _ = press(t, m, key('1'))
	if m.svcPrompt != nil || m.activeTab != tabServices {
		t.Fatalf("a digit at the prompt: prompt %v, tab %v", m.svcPrompt, m.activeTab)
	}
	m, _ = press(t, m, key('X'))
	m, cmd = press(t, m, key('y'))
	if cmd == nil || m.svcBusy != "ssh.service" {
		t.Fatalf("y did not dispatch the action (busy %q)", m.svcBusy)
	}

	// The result is reported, and the list is fetched again.
	next, cmd := m.Update(svcActionMsg{verb: "stop", unit: "ssh.service", err: errors.New("Access denied")})
	m = next.(Model)
	if m.svcBusy != "" || cmd == nil {
		t.Errorf("after the action: busy %q, refresh %v", m.svcBusy, cmd != nil)
	}
	if !strings.Contains(m.View(), "Access denied") {
		t.Error("the failure is not shown")
	}
}

func TestServiceStatusOverlay(t *testing.T) {
	m := servicesTabModel(t, svcSnap(unit("ssh", "active", "running")))
	m, cmd := press(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.svcStatus == nil || cmd == nil {
		t.Fatal("enter did not open the status overlay")
	}
	next, _ := m.Update(svcStatusMsg{unit: "ssh.service", text: "● ssh.service - OpenSSH\n   Active: active (running)"})
	m = next.(Model)
	if v := m.View(); !strings.Contains(v, "Active: active (running)") {
		t.Errorf("status not shown:\n%s", v)
	}
	// Keys belong to the overlay: S does not prompt.
	m, _ = press(t, m, key('S'))
	if m.svcPrompt != nil {
		t.Error("S reached the list behind the overlay")
	}
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.svcStatus != nil {
		t.Error("esc did not close the overlay")
	}
}

func TestFailedServiceRaisesAlert(t *testing.T) {
	m := testModel()
	next, _ := m.Update(servicesMsg(svcSnap(unit("bad", "failed", "failed"), unit("ssh", "active", "running"))))
	m = next.(Model)
	conds := m.currentAlertConds()
	c, ok := conds["svc:bad.service"]
	if !ok || c.sev != sevWarn || !strings.Contains(c.msg, "bad.service") {
		t.Fatalf("conds = %v", conds)
	}
	if _, ok := conds["svc:ssh.service"]; ok {
		t.Error("a running unit raised an alert")
	}
	m.cfg.ServicesEnabled = false
	if _, ok := m.currentAlertConds()["svc:bad.service"]; ok {
		t.Error("services_enabled = false still alerts")
	}
}

// systemctl is forked every slow round with the tab open, and every
// svcBackgroundEvery rounds otherwise.
func TestServicesPollCadence(t *testing.T) {
	m := testModel()
	m.slowEvery = 5
	due := func() (n int) {
		for i := 1; i <= 5*svcBackgroundEvery; i++ {
			m.tickCount = i
			if m.servicesDue() {
				n++
			}
		}
		return n
	}
	if n := due(); n != 1 {
		t.Errorf("background: %d polls in %d slow rounds, want 1", n, svcBackgroundEvery)
	}
	m.activeTab = tabServices
	if n := due(); n != svcBackgroundEvery {
		t.Errorf("tab open: %d polls in %d slow rounds, want one each", n, svcBackgroundEvery)
	}
	m.cfg.ServicesEnabled = false
	if n := due(); n != 0 {
		t.Errorf("disabled: %d polls", n)
	}
}

func TestServicesTabSaysWhyItIsEmpty(t *testing.T) {
	m := servicesTabModel(t, probe.ServicesSnapshot{Reason: "systemd is not the init system here", TakenAt: time.Now()})
	if v := m.View(); !strings.Contains(v, "systemd is not the init system here") {
		t.Errorf("reason not shown:\n%s", v)
	}
	m.cfg.ServicesEnabled = false
	if v := m.View(); !strings.Contains(v, "services_enabled = false") {
		t.Errorf("disabled not explained:\n%s", v)
	}
}

// On a terminal too narrow for every tab, the header still shows the one
// you are on.
func TestHeaderKeepsActiveTabVisible(t *testing.T) {
	m := testModel()
	next, _ := m.Update(tea.WindowSizeMsg{Width: 90, Height: 30})
	m = next.(Model)
	for tb := tab(0); tb < numTabs; tb++ {
		m.activeTab = tb
		h := ansiRE.ReplaceAllString(m.renderHeader(), "")
		if !strings.Contains(h, tabSpecs[tb].title) {
			t.Errorf("tab %d: header %q does not show %q", tb, h, tabSpecs[tb].title)
		}
	}
}

// At the uConsole's 120 columns the whole strip fits, badges included, on
// every tab: it gives up the size readout and the padding first.
func TestHeaderFitsEveryTabAt120Columns(t *testing.T) {
	m := testModel() // 120x40
	next, _ := m.Update(servicesMsg(svcSnap(unit("bad", "failed", "failed"))))
	m = next.(Model)
	m.alerts.update(map[string]alertCond{"a": {sevWarn, "a"}, "b": {sevWarn, "b"}, "c": {sevWarn, "c"}}, time.Now())
	m.paused = true
	for tb := tab(0); tb < numTabs; tb++ {
		m.activeTab = tb
		h := ansiRE.ReplaceAllString(m.renderHeader(), "")
		for _, spec := range tabSpecs {
			if !strings.Contains(h, spec.title) {
				t.Errorf("tab %d: header %q lacks %q", tb, h, spec.title)
			}
		}
		if strings.Contains(h, "…") {
			t.Errorf("tab %d: header cut: %q", tb, h)
		}
	}
}

func TestTabNamesAndJumpKeys(t *testing.T) {
	for _, c := range []struct {
		name string
		want tab
	}{{"kernel", tabKernel}, {"dmesg", tabKernel}, {"services", tabServices}, {"systemd", tabServices}} {
		if got := tabFromName(c.name); got != c.want {
			t.Errorf("tabFromName(%q) = %v, want %v", c.name, got, c.want)
		}
	}
	seen := map[string]bool{}
	for tb := tab(0); tb < numTabs; tb++ {
		k := tb.jumpKey()
		if seen[k] {
			t.Errorf("jump key %s used twice", k)
		}
		seen[k] = true
		if got, ok := tabForKey(k); !ok || got != tb {
			t.Errorf("tabForKey(%s) = %v", k, got)
		}
	}
}
