//go:build windows

package terminal

import (
	"errors"
	"fmt"
	"sync"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"

	"reasonix/internal/proc"
)

type windowsTerminalProcess struct {
	console     windows.Handle
	process     windows.ProcessInformation
	input       windows.Handle
	output      windows.Handle
	closeOnce   sync.Once
	consoleOnce sync.Once
	job         uintptr
}

func Available() (bool, string) {
	dll := windows.NewLazySystemDLL("kernel32.dll")
	for _, name := range []string{"CreatePseudoConsole", "ResizePseudoConsole", "ClosePseudoConsole", "InitializeProcThreadAttributeList", "UpdateProcThreadAttribute"} {
		if dll.NewProc(name).Find() != nil {
			return false, "integrated terminal requires Windows 10 version 1809 or newer"
		}
	}
	return true, ""
}

func Start(spec Spec) (Process, error) {
	if spec.AccessToken != 0 && spec.Env == nil {
		return nil, errors.New("selected execution identity requires an explicit environment")
	}
	if ok, reason := Available(); !ok {
		return nil, errors.New(reason)
	}
	command, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(append([]string{spec.Path}, spec.Args...)))
	if err != nil {
		return nil, err
	}
	dir, err := windows.UTF16PtrFromString(spec.Dir)
	if err != nil {
		return nil, err
	}
	p := &windowsTerminalProcess{}
	started := false
	defer func() {
		if !started {
			_ = p.Close()
		}
	}()
	var input, output windows.Handle
	if err := windows.CreatePipe(&input, &p.input, nil, 0); err != nil {
		return nil, err
	}
	defer windows.CloseHandle(input)
	if err := windows.CreatePipe(&p.output, &output, nil, 0); err != nil {
		return nil, err
	}
	defer windows.CloseHandle(output)
	if err := windows.CreatePseudoConsole(windows.Coord{X: int16(spec.Cols), Y: int16(spec.Rows)}, input, output, 0, &p.console); err != nil {
		return nil, err
	}
	attributes, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return nil, err
	}
	defer attributes.Delete()
	// PSEUDOCONSOLE takes the opaque handle value, unlike pointer-valued attributes.
	update := windows.NewLazySystemDLL("kernel32.dll").NewProc("UpdateProcThreadAttribute")
	ok, _, updateErr := update.Call(uintptr(unsafe.Pointer(attributes.List())), 0, windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, uintptr(p.console), unsafe.Sizeof(p.console), 0, 0)
	if ok == 0 {
		return nil, fmt.Errorf("attach pseudo console: %w", updateErr)
	}
	si := windows.StartupInfoEx{StartupInfo: windows.StartupInfo{Cb: uint32(unsafe.Sizeof(windows.StartupInfoEx{})), Flags: windows.STARTF_USESTDHANDLES}, ProcThreadAttributeList: attributes.List()}
	flags := uint32(windows.EXTENDED_STARTUPINFO_PRESENT)
	if spec.TrackChildren {
		flags |= windows.CREATE_SUSPENDED
	}
	var environment *uint16
	if spec.Env != nil {
		block := []uint16{}
		for _, item := range spec.Env {
			block = append(block, utf16.Encode([]rune(item))...)
			block = append(block, 0)
		}
		block = append(block, 0)
		if len(block) == 1 {
			block = append(block, 0)
		}
		environment = &block[0]
		flags |= windows.CREATE_UNICODE_ENVIRONMENT
	}
	if spec.AccessToken != 0 {
		err = windows.CreateProcessAsUser(windows.Token(spec.AccessToken), nil, command, nil, nil, false, flags, environment, dir, &si.StartupInfo, &p.process)
	} else {
		err = windows.CreateProcess(nil, command, nil, nil, false, flags, environment, dir, &si.StartupInfo, &p.process)
	}
	if err != nil {
		return nil, fmt.Errorf("start terminal with selected identity: %w", err)
	}
	if spec.TrackChildren {
		p.job = proc.AssignJobProcess(uintptr(p.process.Process))
		if p.job == 0 {
			_ = p.Close()
			return nil, proc.ErrProcessTrackingUnavailable
		}
		if _, err := windows.ResumeThread(p.process.Thread); err != nil {
			return nil, fmt.Errorf("resume tracked terminal: %w", err)
		}
	}
	started = true
	return p, nil
}

func (p *windowsTerminalProcess) Read(data []byte) (int, error) {
	var count uint32
	err := windows.ReadFile(p.output, data, &count, nil)
	return int(count), err
}

func (p *windowsTerminalProcess) Write(data []byte) (int, error) {
	var count uint32
	err := windows.WriteFile(p.input, data, &count, nil)
	return int(count), err
}

func (p *windowsTerminalProcess) Resize(cols, rows int) error {
	return windows.ResizePseudoConsole(p.console, windows.Coord{X: int16(cols), Y: int16(rows)})
}

func (p *windowsTerminalProcess) Wait() (int, error) {
	if _, err := windows.WaitForSingleObject(p.process.Process, windows.INFINITE); err != nil {
		return -1, err
	}
	var code uint32
	err := windows.GetExitCodeProcess(p.process.Process, &code)
	// Release ConPTY's writer after process exit so readers can drain and see EOF.
	p.closeConsole()
	if err != nil {
		return -1, err
	}
	return int(code), nil
}

func (p *windowsTerminalProcess) closeConsole() {
	p.consoleOnce.Do(func() {
		if p.console != 0 {
			windows.ClosePseudoConsole(p.console)
		}
	})
}

func (p *windowsTerminalProcess) Close() error {
	var closeErr error
	p.closeOnce.Do(func() {
		proc.FinishTracked(p.job)
		if p.process.Process != 0 {
			_ = windows.TerminateProcess(p.process.Process, 1)
		}
		p.closeConsole()
		for _, handle := range []windows.Handle{p.process.Process, p.process.Thread, p.input, p.output} {
			if handle != 0 {
				closeErr = errors.Join(closeErr, windows.CloseHandle(handle))
			}
		}
	})
	return closeErr
}
