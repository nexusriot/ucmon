package probe

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseKmsgHeaderLevelAndSeq(t *testing.T) {
	h, ok := parseKmsgHeader("3,1234,5000000,-;mmc0: error")
	if !ok || h.level != 3 || h.seq != 1234 || h.usec != 5000000 || h.text != "mmc0: error" {
		t.Fatalf("parseKmsgHeader = %+v, %v", h, ok)
	}
	// Facility 3 (daemon), severity 6: user space, not the kernel.
	if _, ok := parseKmsgHeader("30,1,1,-;systemd[1]: started"); ok {
		t.Error("a user-space record was accepted")
	}
	if _, ok := parseKmsgHeader(" SUBSYSTEM=usb"); ok {
		t.Error("a continuation line was accepted")
	}
}

func TestReadAllKeepsEveryKernelRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kmsg")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	w, err := OpenKmsgAt(path)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("6,10,100,-;usb 1-1: new high-speed USB device\n" +
		"30,11,101,-;systemd[1]: not the kernel\n" +
		"3,12,102,-;mmcblk0: error -110 transferring data\n")
	f.Close()

	evs, recs, err := w.ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 2 || recs[0].Seq != 10 || recs[0].Level != 6 || recs[1].Level != 3 {
		t.Fatalf("records = %+v", recs)
	}
	if len(evs) != 1 || evs[0].Kind != KernelStorageError {
		t.Fatalf("events = %+v", evs)
	}
}

// Only a character device has history worth reading; a FIFO stand-in's
// records belong to the watcher.
func TestBacklogSkipsNonDevices(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kmsg")
	if err := os.WriteFile(path, []byte("6,1,1,-;hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	recs, err := readKmsgBacklogAt(path)
	if err != nil || len(recs) != 0 {
		t.Fatalf("backlog of a regular file = %v, %v", recs, err)
	}
}
