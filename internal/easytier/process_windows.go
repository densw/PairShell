//go:build windows

package easytier

import (
	"errors"
	"strconv"
	"strings"
	"sync"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

type coreProcess struct {
	job, process windows.Handle
	done         chan struct{}
	once         sync.Once
	rpc          int
}

func (p *coreProcess) Done() <-chan struct{} { return p.done }
func (p *coreProcess) Close() error {
	var err error
	p.once.Do(func() { err = windows.CloseHandle(p.job); <-p.done; windows.CloseHandle(p.process) })
	return err
}

func startCore(core, config, work string) (managedProcess, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		windows.CloseHandle(job)
		return nil, err
	}
	app, err := windows.UTF16PtrFromString(core)
	if err != nil {
		windows.CloseHandle(job)
		return nil, err
	}
	rpc, err := reservePort()
	if err != nil {
		windows.CloseHandle(job)
		return nil, err
	}
	args := []string{core, "-c", config, "-r", "127.0.0.1:" + strconv.Itoa(rpc), "--rpc-portal-whitelist", "::1/128", "--disable-env-parsing"}
	cmd, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(args))
	if err != nil {
		windows.CloseHandle(job)
		return nil, err
	}
	cwd, err := windows.UTF16PtrFromString(work)
	if err != nil {
		windows.CloseHandle(job)
		return nil, err
	}
	env := utf16.Encode([]rune(strings.Join(cleanEnvironment(), "\x00") + "\x00\x00"))
	startup := windows.StartupInfo{Cb: uint32(unsafe.Sizeof(windows.StartupInfo{}))}
	var pi windows.ProcessInformation
	if err = windows.CreateProcess(app, cmd, nil, nil, false, windows.CREATE_SUSPENDED|windows.CREATE_NO_WINDOW|windows.CREATE_UNICODE_ENVIRONMENT, &env[0], cwd, &startup, &pi); err != nil {
		windows.CloseHandle(job)
		return nil, err
	}
	defer windows.CloseHandle(pi.Thread)
	if err = windows.AssignProcessToJobObject(job, pi.Process); err == nil {
		_, err = windows.ResumeThread(pi.Thread)
	}
	if err != nil {
		windows.TerminateProcess(pi.Process, 1)
		windows.WaitForSingleObject(pi.Process, 5000)
		windows.CloseHandle(pi.Process)
		windows.CloseHandle(job)
		return nil, err
	}
	p := &coreProcess{job: job, process: pi.Process, done: make(chan struct{}), rpc: rpc}
	go func() { windows.WaitForSingleObject(pi.Process, windows.INFINITE); close(p.done) }()
	select {
	case <-p.done:
		p.Close()
		return nil, errors.New("Core exited during startup")
	default:
	}
	return p, nil
}
