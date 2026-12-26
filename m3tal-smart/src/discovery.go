package main

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var (
	pciAddrRe         = regexp.MustCompile(`0000:[0-9a-fA-F]{2}:[0-9a-fA-F]{2}\.[0-9a-fA-F]`)
	monitoredDevPathRe = regexp.MustCompile(`^/dev/(?:nvme[0-9]+n[0-9]+|nvme[0-9]+|sd[a-z]+|hd[a-z]+|vd[a-z]+)$`)
)

func isIgnoredBlockName(name string) bool {
	for _, prefix := range []string{"loop", "ram", "zram", "dm-", "md", "sr", "fd", "zd", "nbd"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

func validateMonitoredDevicePath(devPath string) bool {
	return monitoredDevPathRe.MatchString(devPath)
}

func readTrimmedFile(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func discoverBlockDevices(sysBlockRoot string) []DiscoveredDrive {
	entries, err := os.ReadDir(sysBlockRoot)
	if err != nil {
		return nil
	}

	var names []string
	for _, e := range entries {
		name := e.Name()
		if !isIgnoredBlockName(name) {
			names = append(names, name)
		}
	}
	sort.Strings(names)

	drives := make([]DiscoveredDrive, 0, len(names))
	for _, name := range names {
		blockDir := filepath.Join(sysBlockRoot, name)
		devDir := filepath.Join(blockDir, "device")
		if _, err := os.Stat(devDir); err != nil {
			continue
		}

		drive := DiscoveredDrive{
			KernelName: name,
			DevicePath: "/dev/" + name,
		}
		if sectorsStr := readTrimmedFile(filepath.Join(blockDir, "size")); sectorsStr != "" {
			if sectors, perr := strconv.ParseUint(sectorsStr, 10, 64); perr == nil {
				drive.CapacityBytes = sectors * 512
			}
		}
		if resolved, rerr := filepath.EvalSymlinks(devDir); rerr == nil {
			matches := pciAddrRe.FindAllString(resolved, -1)
			if len(matches) > 0 {
				drive.ControllerPCI = matches[len(matches)-1]
			}
		}

		if strings.HasPrefix(name, "nvme") {
			populateNVMeSysfs(&drive, blockDir, devDir)
		} else {
			populateSCSISysfs(&drive, blockDir, devDir)
		}

		drives = append(drives, drive)
	}
	return drives
}

func populateNVMeSysfs(drive *DiscoveredDrive, blockDir, devDir string) {
	drive.Protocol = ProtocolNVMe
	drive.Model = readTrimmedFile(filepath.Join(devDir, "model"))
	drive.Serial = readTrimmedFile(filepath.Join(devDir, "serial"))
	drive.Firmware = readTrimmedFile(filepath.Join(devDir, "firmware_rev"))
	drive.EUI64 = readTrimmedFile(filepath.Join(blockDir, "eui"))
	drive.NGUID = readTrimmedFile(filepath.Join(blockDir, "nguid"))
	drive.WWN = readTrimmedFile(filepath.Join(blockDir, "wwid"))
	if drive.Vendor == "" {
		drive.Vendor = "NVMe"
	}
}

func populateSCSISysfs(drive *DiscoveredDrive, blockDir, devDir string) {
	drive.Vendor = readTrimmedFile(filepath.Join(devDir, "vendor"))
	drive.Model = readTrimmedFile(filepath.Join(devDir, "model"))
	drive.Firmware = readTrimmedFile(filepath.Join(devDir, "rev"))
	drive.WWN = readTrimmedFile(filepath.Join(devDir, "wwid"))
	if drive.WWN == "" {
		drive.WWN = readTrimmedFile(filepath.Join(blockDir, "wwid"))
	}
	drive.Serial = readTrimmedFile(filepath.Join(devDir, "serial"))
	sasAddr := readTrimmedFile(filepath.Join(devDir, "sas_address"))
	transport := strings.ToLower(readTrimmedFile(filepath.Join(devDir, "transport")))

	if sasAddr != "" || transport == "sas" || strings.Contains(strings.ToLower(drive.Vendor), "sas") {
		drive.Protocol = ProtocolSASOutOfScope
		drive.OutOfScope = true
		drive.OutOfScopeReason = "SAS/SCSI drive health is owned by m3tal-hba-monitor"
		return
	}

	resolved, _ := filepath.EvalSymlinks(devDir)
	isATA := strings.EqualFold(drive.Vendor, "ATA") ||
		transport == "sata" ||
		strings.Contains(resolved, "/ata") ||
		strings.HasPrefix(drive.KernelName, "hd")
	if isATA {
		drive.Protocol = ProtocolSATA
		return
	}

	// Non-SAS SCSI disks (including USB bridges and virtualized disks) are probed as SATA/ATA
	// via smartctl/SAT if supported, rather than misreporting as SAS.
	drive.Protocol = ProtocolSATA
}
