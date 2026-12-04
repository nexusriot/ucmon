package probe

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"
)

// systemctlPaths are checked before PATH, as for mmcli and iw. A var so tests
// can point it at a fake.
var systemctlPaths = []string{"/usr/bin/systemctl", "/bin/systemctl"}

// systemdRunDir exists only when systemd is PID 1 (sd_booted(3)). Without it
// systemctl is installed but has nothing to talk to — a container, or a board
// booted with another init.
var systemdRunDir = "/run/systemd/system"

// ServiceUnit is one systemd service as `systemctl list-units` reports it.
type ServiceUnit struct {
	Name        string // "ssh.service"
	Load        string // loaded, not-found, masked, error
	Active      string // active, inactive, failed, activating, deactivating, reloading
	Sub         string // running, exited, dead, failed, auto-restart, …
	Description string
}

// Failed reports whether the unit is in the failed state.
func (u ServiceUnit) Failed() bool { return u.Active == "failed" }

// ServicesSnapshot is the service list, or why there is none.
type ServicesSnapshot struct {
	Available bool
	Reason    string // why Available is false
	Units     []ServiceUnit
	TakenAt   time.Time
}

// Failed counts the failed units.
func (s ServicesSnapshot) Failed() int {
	n := 0
	for _, u := range s.Units {
		if u.Failed() {
			n++
		}
	}
	return n
}

func systemctlPath() string {
	for _, p := range systemctlPaths {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	if p, err := exec.LookPath("systemctl"); err == nil {
		return p
	}
	return ""
}

// systemctl finds the binary and checks systemd is running, or says why not.
func systemctl() (string, error) {
	bin := systemctlPath()
	if bin == "" {
		return "", errors.New("systemctl not found")
	}
	if _, err := os.Stat(systemdRunDir); err != nil {
		return "", errors.New("systemd is not the init system here")
	}
	return bin, nil
}

// ListServices lists the service units systemd has loaded, failed ones first.
// A host without systemd yields Available=false with the reason, not an
// error: the tab says so and everything else carries on.
func ListServices() ServicesSnapshot {
	snap := ServicesSnapshot{TakenAt: time.Now()}
	bin, err := systemctl()
	if err != nil {
		snap.Reason = err.Error()
		return snap
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "list-units", "--type=service", "--all",
		"--plain", "--no-legend", "--no-pager").Output()
	if err != nil {
		snap.Reason = "systemctl list-units: " + errReason(err)
		return snap
	}
	snap.Available = true
	snap.Units = parseServiceUnits(string(out))
	return snap
}

// parseServiceUnits reads `systemctl list-units --plain --no-legend` lines:
// "UNIT LOAD ACTIVE SUB DESCRIPTION…". Units systemd only knows by name — a
// dependency on something not installed, "not-found" and inactive — are
// dropped: there is nothing to see or do about them.
func parseServiceUnits(s string) []ServiceUnit {
	var units []ServiceUnit
	for _, line := range strings.Split(s, "\n") {
		f := strings.Fields(line)
		// Some systemd versions mark failed units with a bullet even
		// with --plain.
		if len(f) > 0 && (f[0] == "●" || f[0] == "*") {
			f = f[1:]
		}
		if len(f) < 4 || !strings.HasSuffix(f[0], ".service") {
			continue
		}
		u := ServiceUnit{
			Name:        Printable(f[0]),
			Load:        f[1],
			Active:      f[2],
			Sub:         f[3],
			Description: Printable(strings.Join(f[4:], " ")),
		}
		if u.Load == "not-found" && !u.Failed() {
			continue
		}
		units = append(units, u)
	}
	sort.SliceStable(units, func(i, j int) bool {
		ri, rj := serviceRank(units[i]), serviceRank(units[j])
		if ri != rj {
			return ri < rj
		}
		return units[i].Name < units[j].Name
	})
	return units
}

// serviceRank orders the list by what needs attention: failed, then units
// in transition, then running, then the rest.
func serviceRank(u ServiceUnit) int {
	switch u.Active {
	case "failed":
		return 0
	case "activating", "deactivating", "reloading":
		return 1
	case "active":
		return 2
	}
	return 3
}

// ServiceVerbs are the actions the Services tab offers.
var ServiceVerbs = []string{"start", "stop", "restart"}

// ServiceAction runs `systemctl <verb> <unit>`. It never asks for a password
// (there is no terminal to ask on behind the TUI): without the privilege, the
// error says so and nothing happens.
func ServiceAction(verb, unit string) error {
	valid := false
	for _, v := range ServiceVerbs {
		valid = valid || v == verb
	}
	if !valid {
		return fmt.Errorf("unsupported action %q", verb)
	}
	if !strings.HasSuffix(unit, ".service") || strings.HasPrefix(unit, "-") {
		return fmt.Errorf("not a service unit: %q", unit)
	}
	bin, err := systemctl()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "--no-ask-password", verb, "--", unit).CombinedOutput()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return errors.New("timed out after 30s; the unit may still be changing state")
	}
	if msg := firstLine(string(out)); msg != "" {
		return errors.New(Printable(msg))
	}
	return err
}

// ServiceStatus is the `systemctl status` text for a unit: its state, main
// PID, memory and the last log lines. systemctl exits non-zero for any unit
// that is not running, so the output counts and the exit code does not.
func ServiceStatus(unit string) (string, error) {
	bin, err := systemctl()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "status", "--no-pager", "--lines=30", "--", unit).CombinedOutput()
	if len(out) == 0 && err != nil {
		return "", err
	}
	lines := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	for i, l := range lines {
		lines[i] = Printable(l)
	}
	return strings.Join(lines, "\n"), nil
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return s
}

// CheckServices reports whether the Services tab can list units.
func CheckServices() Capability {
	c := Capability{
		Name:    "systemd services",
		Source:  "systemctl",
		Affects: "the Services tab and failed-unit alerts",
	}
	bin, err := systemctl()
	if err != nil {
		c.Status = CapAbsent
		c.Detail = err.Error()
		return c
	}
	c.Source = bin
	snap := ListServices()
	if !snap.Available {
		c.Status = CapAbsent
		c.Detail = snap.Reason
		return c
	}
	c.Status = CapPresent
	c.Detail = fmt.Sprintf("%s, %d failed", plural(len(snap.Units), "service", "services"), snap.Failed())
	if os.Geteuid() != 0 {
		c.Detail += "; start/stop/restart need root or a polkit rule"
	}
	return c
}
