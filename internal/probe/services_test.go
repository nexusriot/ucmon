package probe

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseServiceUnits(t *testing.T) {
	out := `ssh.service                 loaded    active   running SSH server
● bad.service               loaded    failed   failed  A broken thing
ghost.service               not-found inactive dead    ghost.service
gone.service                not-found failed   failed  gone.service
cron.service                loaded    inactive dead    Regular background program processing daemon
nm.service                  loaded    activating start Network Manager
foo.socket                  loaded    active   listening not a service
`
	units := parseServiceUnits(out)
	var names []string
	for _, u := range units {
		names = append(names, u.Name)
	}
	want := []string{"bad.service", "gone.service", "nm.service", "ssh.service", "cron.service"}
	if len(names) != len(want) {
		t.Fatalf("units = %v, want %v", names, want)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("units = %v, want %v", names, want)
		}
	}
	if units[0].Description != "A broken thing" || !units[0].Failed() {
		t.Errorf("first unit = %+v", units[0])
	}
}

// A host without systemd is a reason, not an error.
func TestListServicesWithoutSystemd(t *testing.T) {
	dir := t.TempDir()
	oldPaths, oldRun := systemctlPaths, systemdRunDir
	t.Cleanup(func() { systemctlPaths, systemdRunDir = oldPaths, oldRun })

	fake := filepath.Join(dir, "systemctl")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	systemctlPaths = []string{fake}
	systemdRunDir = filepath.Join(dir, "absent")

	snap := ListServices()
	if snap.Available || snap.Reason == "" {
		t.Fatalf("ListServices without systemd = %+v", snap)
	}
	if err := ServiceAction("restart", "ssh.service"); err == nil {
		t.Error("ServiceAction ran without systemd")
	}
}

func TestListServicesThroughFakeSystemctl(t *testing.T) {
	dir := t.TempDir()
	oldPaths, oldRun := systemctlPaths, systemdRunDir
	t.Cleanup(func() { systemctlPaths, systemdRunDir = oldPaths, oldRun })

	fake := filepath.Join(dir, "systemctl")
	script := "#!/bin/sh\ncase \"$1\" in\n" +
		"list-units) echo 'ssh.service loaded active running OpenSSH'; echo 'x.service loaded failed failed X' ;;\n" +
		"--no-ask-password) echo \"Failed to $2 $4: Access denied\" >&2; exit 4 ;;\n" +
		"esac\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	systemctlPaths = []string{fake}
	systemdRunDir = dir

	snap := ListServices()
	if !snap.Available || len(snap.Units) != 2 || snap.Failed() != 1 || snap.Units[0].Name != "x.service" {
		t.Fatalf("snapshot = %+v", snap)
	}
	err := ServiceAction("restart", "ssh.service")
	if err == nil || err.Error() != "Failed to restart ssh.service: Access denied" {
		t.Errorf("ServiceAction error = %v", err)
	}
	if err := ServiceAction("mask", "ssh.service"); err == nil {
		t.Error("an unsupported verb was run")
	}
	if err := ServiceAction("stop", "--force"); err == nil {
		t.Error("an option was accepted as a unit")
	}
}
