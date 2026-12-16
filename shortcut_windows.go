//go:build windows

package main

// createShortcut writes a .lnk file with Windows' own Shell Link object (IShellLinkW and
// IPersistFile through COM), the same way installers do.

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	ole32                = windows.NewLazySystemDLL("ole32.dll")
	procCoInitializeEx   = ole32.NewProc("CoInitializeEx")
	procCoUninitialize   = ole32.NewProc("CoUninitialize")
	procCoCreateInstance = ole32.NewProc("CoCreateInstance")

	clsidShellLink  = windows.GUID{Data1: 0x00021401, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidIShellLinkW  = windows.GUID{Data1: 0x000214F9, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidIPersistFile = windows.GUID{Data1: 0x0000010B, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
)

const (
	coinitApartmentThreaded = 0x2
	clsctxInprocServer      = 0x1

	// Method positions in the vtables.
	vtQueryInterface  = 0
	vtRelease         = 2
	vtSetDescription  = 7
	vtSetWorkingDir   = 9
	vtSetArguments    = 11
	vtSetIconLocation = 17
	vtSetPath         = 20
	vtPersistFileSave = 6
)

// comObject is a COM interface pointer: its first word points at the method table.
type comObject struct{ vtbl *[32]uintptr }

// comCall calls method index of a COM object.
func comCall(obj *comObject, index int, args ...uintptr) error {
	fn := obj.vtbl[index]
	hr, _, _ := syscall.SyscallN(fn, append([]uintptr{uintptr(unsafe.Pointer(obj))}, args...)...)
	if int32(hr) < 0 {
		return fmt.Errorf("COM error 0x%08x", uint32(hr))
	}
	return nil
}

func createShortcut(link, target, args, workDir, description string) error {
	// The strings must stay reachable until the calls are done: Go doesn't know Windows reads them.
	var keep []*uint16
	defer runtime.KeepAlive(&keep)
	utf16 := func(s string) uintptr {
		p, _ := windows.UTF16PtrFromString(s)
		keep = append(keep, p)
		return uintptr(unsafe.Pointer(p))
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded)
	if int32(hr) >= 0 { // S_OK or S_FALSE: balance it
		defer procCoUninitialize.Call()
	}

	var shellLink *comObject
	hr, _, _ = procCoCreateInstance.Call(uintptr(unsafe.Pointer(&clsidShellLink)), 0, clsctxInprocServer,
		uintptr(unsafe.Pointer(&iidIShellLinkW)), uintptr(unsafe.Pointer(&shellLink)))
	if int32(hr) < 0 || shellLink == nil {
		return fmt.Errorf("creating a shortcut: COM error 0x%08x", uint32(hr))
	}
	defer comCall(shellLink, vtRelease)

	steps := []struct {
		index int
		args  []uintptr
	}{
		{vtSetPath, []uintptr{utf16(target)}},
		{vtSetArguments, []uintptr{utf16(args)}},
		{vtSetWorkingDir, []uintptr{utf16(workDir)}},
		{vtSetDescription, []uintptr{utf16(description)}},
		{vtSetIconLocation, []uintptr{utf16(target), 0}},
	}
	for _, s := range steps {
		if err := comCall(shellLink, s.index, s.args...); err != nil {
			return err
		}
	}

	var persist *comObject
	if err := comCall(shellLink, vtQueryInterface, uintptr(unsafe.Pointer(&iidIPersistFile)), uintptr(unsafe.Pointer(&persist))); err != nil {
		return err
	}
	if persist == nil {
		return fmt.Errorf("creating a shortcut: no IPersistFile")
	}
	defer comCall(persist, vtRelease)
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		return err
	}
	return comCall(persist, vtPersistFileSave, utf16(link), 1)
}
