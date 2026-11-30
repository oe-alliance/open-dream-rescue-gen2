//go:build !dm520

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The driver module that ties a kernel release to this receiver family.
func sharedKernelChip() string {
	if bankedKernel {
		return "bcm7435.ko"
	}
	return "bcm7439.ko"
}

// inspectInstalledRoot reads the release metadata and driver set of an
// installed slot-1 image: the same fields sharedKernelStatus compares a
// candidate shared kernel against.
func inspectInstalledRoot(root string) *slotInspection {
	s := &slotInspection{drivers: map[string]bool{}}
	read := func(rel string, use func(map[string]string)) {
		if b, err := os.ReadFile(filepath.Join(root, rel)); err == nil && len(b) <= 32768 {
			use(imageProperties(b))
		}
	}
	read("etc/os-release", func(p map[string]string) { s.osID = p["ID"] })
	read("usr/lib/os-release", func(p map[string]string) { s.usrID = p["ID"] })
	read("usr/lib/enigma.info", func(p map[string]string) { s.features = p })
	matches, _ := filepath.Glob(filepath.Join(root, "lib/modules/*/extra/"+sharedKernelChip()))
	for _, m := range matches {
		if rel, err := filepath.Rel(root, m); err == nil {
			s.drivers[filepath.ToSlash(rel)] = true
		}
	}
	return s
}

func primaryImageOS(s *slotInspection) string {
	id := strings.ToLower(s.osID)
	if id == "" {
		id = strings.ToLower(s.usrID)
	}
	return id
}

// readInternalKernel copies the kernel currently flashed to the shared boot
// area into a regular file, sized exactly, so sharedKernelStatus can read it.
func readInternalKernel() (string, error) {
	f, err := os.CreateTemp(runDir, "shared-kernel-")
	if err != nil {
		return "", err
	}
	if err := backupKernel(f); err != nil {
		f.Close()
		os.Remove(f.Name())
		return "", err
	}
	name := f.Name()
	return name, f.Close()
}

// copySlotKernel extracts the bootable kernel that the slot-1 image carries in
// its own /boot: the canonical source for restoring the shared kernel.
func copySlotKernel(root, dst string) error {
	matches, err := filepath.Glob(filepath.Join(root, imageKernelPrefix+"*-"+model))
	if err != nil {
		return err
	}
	var pick string
	var newest time.Time
	for _, m := range matches {
		st, err := os.Lstat(m)
		if err != nil || !st.Mode().IsRegular() {
			continue
		}
		if pick == "" || st.ModTime().After(newest) {
			pick, newest = m, st.ModTime()
		}
	}
	if pick == "" {
		return fmt.Errorf("Slot 1 carries no %s boot kernel to restore from", modelName)
	}
	in, err := os.Open(pick)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := bounded(out, in, maxKernel); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// sharedKernelHealth reports "overwritten" when multiboot is configured, slot 1
// is an image that owns the shared kernel, but the flashed kernel is no longer
// that multiboot kernel: a guest image replaced it. It returns "" whenever the
// question does not apply, so a single-image box and a DreamOS slot 1 never
// raise an alarm.
func sharedKernelHealth(l Layout) string {
	if !l.Multi {
		return ""
	}
	s, err := lookup(l, 1)
	if err != nil || s.Device != rootDev || s.Folder != "linuxrootfs1" {
		return ""
	}
	state := ""
	mounted(rootDev, rootFS, false, func(base string) error {
		root := slotRoot(base, s)
		if !installed(root) {
			return nil
		}
		insp := inspectInstalledRoot(root)
		if osID := primaryImageOS(insp); osID == "opendreambox" || osID == "dreamos" {
			return nil
		}
		current, err := readInternalKernel()
		if err != nil {
			state = "overwritten"
			return nil
		}
		defer os.Remove(current)
		if status, err := sharedKernelStatus(current, insp); err == nil {
			if status == "multiboot" {
				state = "ok"
			} else {
				state = "overwritten"
			}
		}
		return nil
	})
	return state
}

// repairSharedKernel restores the shared kernel from the slot-1 image after a
// guest image has overwritten it. It validates the slot-1 kernel, backs up the
// current one, writes and verifies the restored kernel, and rolls back on a
// failed write. It is a no-op when the shared kernel is already valid.
func repairSharedKernel() error {
	l, err := layout()
	if err != nil {
		return err
	}
	s, err := lookup(l, 1)
	if err != nil || !l.Multi || s.Device != rootDev || s.Folder != "linuxrootfs1" {
		return errors.New("Multiboot with slot 1 on the internal image is required")
	}
	dir, err := os.MkdirTemp(runDir, "repair-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	source := Plan{Directory: dir, Kernel: filepath.Join(dir, "kernel")}
	var insp *slotInspection
	if err := mounted(rootDev, rootFS, false, func(base string) error {
		root := slotRoot(base, s)
		if !installed(root) {
			return errors.New("Slot 1 image is empty or unreadable")
		}
		insp = inspectInstalledRoot(root)
		if osID := primaryImageOS(insp); osID == "opendreambox" || osID == "dreamos" {
			return errors.New("Slot 1 runs DreamOS, which supplies its own kernel")
		}
		return copySlotKernel(root, source.Kernel)
	}); err != nil {
		return err
	}
	if status, err := sharedKernelStatus(source.Kernel, insp); err != nil || status != "multiboot" {
		return fmt.Errorf("Slot 1 does not contain a verified %s multiboot kernel", modelName)
	}
	if current, err := readInternalKernel(); err == nil {
		defer os.Remove(current)
		if status, _ := sharedKernelStatus(current, insp); status == "multiboot" {
			job("done", "The shared kernel is already valid. No change was needed.")
			return nil
		}
	}
	job("working", "Restoring the slot 1 kernel to the shared boot area")
	if err := prepareClassicKernel(source); err != nil {
		return err
	}
	previous := filepath.Join(dir, "previous")
	backup, err := os.Create(previous)
	if err != nil {
		return err
	}
	if err := backupKernel(backup); err != nil {
		backup.Close()
		return err
	}
	if err := backup.Close(); err != nil {
		return err
	}
	if err := flashKernel(source); err != nil {
		job("working", "Restoring the previous kernel")
		if restore := flashKernel(Plan{Kernel: previous}); restore != nil {
			return fmt.Errorf("Kernel write failed (%v); restoring the previous kernel failed: %w", err, restore)
		}
		return fmt.Errorf("Previous kernel restored without changes: %w", err)
	}
	job("done", "Shared kernel restored from slot 1. Your images can start again.")
	return nil
}
