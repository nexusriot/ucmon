package ui

import (
	"fmt"
	"strings"

	"github.com/nexusriot/ucmon/internal/probe"
)

// diskState is the Disk tab: filesystems, block-device rates and card wear.
type diskState struct {
	disks       []probe.DiskInfo
	diskIOs     []probe.DiskIOInfo
	diskSampler *probe.DiskSampler
	// hiddenDisks are the disks whose every mount disk_ignore hides.
	hiddenDisks map[string]bool
	storage     []probe.StorageHealth
}

func newDiskState() diskState {
	return diskState{diskSampler: probe.NewDiskSampler()}
}

func (m *Model) applyDisk(msg diskMsg) {
	m.done(fetchDisk)
	m.hiddenDisks = m.hiddenDisksOf(msg.disks)
	m.disks = m.keepDisks(msg.disks)
	m.diskIOs = msg.ios
}

// applyHealth takes the slow-cadence storage-wear and modem readings.
func (m *Model) applyHealth(msg healthMsg) {
	m.done(fetchHealth)
	m.storage = msg.storage
	hadModem := m.modem.Present
	m.modem = msg.modem
	if hadModem != m.modem.Present {
		m.netVP.Height = m.calcNetVPHeight()
	}
}

func (m Model) viewDisk() string {
	w := m.boxWidth()

	var b strings.Builder
	title := titleStyle.Render("Disk Usage")
	if psi := m.psiLine(m.psi.IO, true); psi != "" {
		title += "   " + subtleStyle.Render("io pressure:") + " " + psi
	}
	b.WriteString(title + "\n\n")

	if len(m.disks) == 0 {
		b.WriteString("Collecting disk data…\n")
		return m.box(b.String())
	}

	barW := min(30, w/3)
	colDev := 16
	colMount := max(12, min(24, w/5))
	colFS := 8
	colTotal := 9
	colUsed := 9
	colFree := 9

	h := fmt.Sprintf("%s  %s  %s  %s  %s  %s  %s\n",
		padRight("DEVICE", colDev),
		padRight("MOUNT", colMount),
		padRight("FS", colFS),
		padRight("TOTAL", colTotal),
		padRight("USED", colUsed),
		padRight("FREE", colFree),
		"USAGE",
	)
	b.WriteString(h)
	b.WriteString(rule(min(w-4, colDev+colMount+colFS+colTotal+colUsed+colFree+barW+20)) + "\n")

	for _, d := range m.disks {
		dev := trunc(d.Device, colDev)
		mount := trunc(d.MountPoint, colMount)
		bar := RenderBarWithLabel("", d.UsedPct, barW)
		// The row fills the box on a narrow panel, so a marker after the
		// bar would be clipped: "ro" goes in the FS column where it fits,
		// and a remount gets its own line below the table.
		fs := d.FSType
		if d.ReadOnly && len(fs)+3 <= colFS {
			fs += " ro"
		}

		b.WriteString(fmt.Sprintf("%s  %s  %s  %s  %s  %s  %s\n",
			padRight(dev, colDev),
			padRight(mount, colMount),
			padRight(fs, colFS),
			padRight(probe.HumanBytes(d.Total), colTotal),
			padRight(probe.HumanBytes(d.Used), colUsed),
			padRight(probe.HumanBytes(d.Free), colFree),
			bar,
		))
	}

	for _, d := range m.disks {
		if d.RemountedRO {
			b.WriteString("\n" + errStyle.Render(fmt.Sprintf(
				"⚠ %s (%s) REMOUNTED READ-ONLY — the kernel hit I/O errors; back up now",
				d.MountPoint, d.Device)))
			b.WriteString("\n")
		}
	}
	if s := m.klog.ioSummary(); s != "" {
		b.WriteString("\n" + errStyle.Render("⚠ "+s) + "\n")
	}

	if len(m.storage) > 0 {
		b.WriteString("\n" + titleStyle.Render("Device health") + "\n")
		for _, h := range m.storage {
			b.WriteString("  " + storageHealthLine(h) + "\n")
		}
	}

	if len(m.diskIOs) > 0 {
		b.WriteString("\n" + titleStyle.Render("Disk I/O") + "\n\n")
		b.WriteString(fmt.Sprintf("%-16s  %12s  %12s\n", "DEVICE", "READ/s", "WRITE/s"))
		b.WriteString(strings.Repeat("─", 44) + "\n")
		for _, io := range m.diskIOs {
			if io.ReadBps == 0 && io.WriteBps == 0 {
				continue
			}
			b.WriteString(fmt.Sprintf("%-16s  %12s  %12s\n",
				trunc(io.Device, 16),
				probe.HumanBytesPerSec(io.ReadBps),
				probe.HumanBytesPerSec(io.WriteBps),
			))
		}
	}

	return m.box(b.String())
}

// storageHealthLine renders one device's wear state.
func storageHealthLine(h probe.StorageHealth) string {
	style := okStyle
	switch h.Severity() {
	case 1:
		style = warnStyle
	case 2:
		style = errStyle
	}

	line := subtleStyle.Render(padRight(h.Device, 10)) + " " +
		subtleStyle.Render(padRight(h.Kind, 5))
	if h.Name != "" {
		line += " " + padRight(trunc(h.Name, 16), 16)
	}
	if h.SizeB > 0 {
		line += " " + subtleStyle.Render(padRight(probe.HumanBytes(h.SizeB), 10))
	}

	switch {
	case h.ReadOnly:
		line += " " + errStyle.Render("READ-ONLY — controller retired it")
	default:
		pct, ok := h.WearPct()
		if ok {
			line += " " + style.Render(fmt.Sprintf("wear %3.0f%%", pct)) + " " +
				RenderBar(pct, 16, wearColor(pct))
		} else {
			line += " " + subtleStyle.Render("no wear data")
		}
		if lbl := h.EOLLabel(); lbl != "" && lbl != "normal" {
			line += " " + style.Render("reserve "+lbl)
		}
	}
	return line
}

// wearColor grades consumed write endurance. The scale is deliberately
// harsher than the disk-usage one: a full filesystem is an inconvenience, a
// worn-out card is an unbootable device.
func wearColor(pct float64) string {
	switch {
	case pct >= 90:
		return "196"
	case pct >= 70:
		return "214"
	case pct >= 50:
		return "226"
	default:
		return "42"
	}
}
