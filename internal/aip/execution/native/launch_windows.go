//go:build windows

package native

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"reasonix/internal/aip/toolset"
	"reasonix/internal/proc"
	"reasonix/internal/secrets"
	"reasonix/internal/tool"
	"reasonix/internal/tool/builtin"
)

// Config identifies an explicitly provisioned local account. Its password
// remains Host-owned; it is passed only to the Windows logon API.
type Config struct {
	Executable string
	Username   string
	Domain     string
	SID        string
	CacheRoot  string
	Password   string `json:"-"`
}

func (c Config) Bind(ctx context.Context, registry *tool.Registry, workspace builtin.Workspace) (toolset.Binding, error) {
	names := registry.Names()
	var selected []string
	for _, name := range names {
		if name == "memory" || name == "remember" || name == "forget" || name == "web_fetch" {
			continue
		}
		if name != "inspect_artifact" {
			if _, ok := tool.LookupBuiltin(name); !ok {
				return toolset.Binding{}, fmt.Errorf("capability %q has no native execution binding", name)
			}
		}
		selected = append(selected, name)
	}
	cache, err := os.MkdirTemp(c.CacheRoot, "aip-execution-")
	if err != nil {
		return toolset.Binding{}, err
	}
	directory, closeDirectory, err := proc.PrepareLaunchDirectory(workspace.Dir)
	if err != nil {
		_ = os.Remove(cache)
		return toolset.Binding{}, err
	}
	workspace.ProcessDirectory = directory
	stream, stop, err := c.start(ctx, cache)
	if err != nil {
		closeDirectory()
		_ = os.Remove(cache)
		return toolset.Binding{}, err
	}
	client, err := newClient(ctx, stream, func() { stop(); closeDirectory(); _ = os.RemoveAll(cache) }, workspace, selected)
	if err != nil {
		return toolset.Binding{}, err
	}
	for _, name := range selected {
		candidate, _ := registry.Get(name)
		registry.Add(client.bind(candidate))
	}
	return toolset.Binding{Close: client.close, ConnectPlugin: client.connectPlugin}, nil
}

type pipeStream struct{ reader, writer *os.File }

func (p *pipeStream) Read(data []byte) (int, error)  { return p.reader.Read(data) }
func (p *pipeStream) Write(data []byte) (int, error) { return p.writer.Write(data) }
func (p *pipeStream) Close() error                   { return errors.Join(p.reader.Close(), p.writer.Close()) }

func createWorkerPipes(owner, worker string) (names [2]string, handles [2]windows.Handle, err error) {
	nonce := make([]byte, 24)
	if _, err = rand.Read(nonce); err != nil {
		return names, handles, err
	}
	base := `\\.\pipe\AIP-execution-` + hex.EncodeToString(nonce)
	names = [2]string{base + "-in", base + "-out"}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;GA;;;" + owner + ")(A;;GA;;;" + worker + ")")
	if err != nil {
		return names, handles, err
	}
	sa := &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	for n, name := range names {
		path, _ := windows.UTF16PtrFromString(name)
		access := uint32(windows.PIPE_ACCESS_OUTBOUND)
		if n == 1 {
			access = windows.PIPE_ACCESS_INBOUND
		}
		handles[n], err = windows.CreateNamedPipe(path, access|windows.FILE_FLAG_OVERLAPPED|windows.FILE_FLAG_FIRST_PIPE_INSTANCE,
			windows.PIPE_TYPE_BYTE|windows.PIPE_WAIT|windows.PIPE_REJECT_REMOTE_CLIENTS, 1, 64<<10, 64<<10, 0, sa)
		if err != nil {
			for _, handle := range handles[:n] {
				_ = windows.CloseHandle(handle)
			}
			return names, [2]windows.Handle{}, fmt.Errorf("create execution pipe: %w", err)
		}
	}
	return names, handles, nil
}

func connectWorkerPipe(ctx context.Context, pipe windows.Handle, expectedPeer uint32) error {
	event, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(event)
	overlap := windows.Overlapped{HEvent: event}
	err = windows.ConnectNamedPipe(pipe, &overlap)
	if err == windows.ERROR_IO_PENDING {
		// The OVERLAPPED and its event must outlive the pending kernel operation,
		// including cancellation; do not wrap the handle in os.File until connected.
		var transferred uint32
		defer func() {
			_ = windows.CancelIoEx(pipe, &overlap)
			_ = windows.GetOverlappedResult(pipe, &overlap, &transferred, true)
		}()
		for {
			if err = ctx.Err(); err != nil {
				return err
			}
			state, waitErr := windows.WaitForSingleObject(event, 20)
			if waitErr != nil {
				return waitErr
			}
			if state == windows.WAIT_OBJECT_0 {
				err = windows.GetOverlappedResult(pipe, &overlap, &transferred, false)
				break
			}
		}
	}
	if err != nil && err != windows.ERROR_PIPE_CONNECTED {
		return fmt.Errorf("connect execution pipe: %w", err)
	}
	var peer uint32
	if err = windows.GetNamedPipeClientProcessId(pipe, &peer); err != nil {
		return fmt.Errorf("inspect execution pipe: %w", err)
	}
	if peer != expectedPeer {
		return fmt.Errorf("execution pipe peer is not the launched worker")
	}
	return nil
}

func (c Config) start(ctx context.Context, cache string) (stream io.ReadWriteCloser, stop func(), err error) {
	if !filepath.IsAbs(c.Executable) || c.Password == "" || c.Username == "" || c.Domain == "" || c.SID == "" {
		return nil, nil, fmt.Errorf("provisioned execution identity is incomplete")
	}
	sid, _, _, err := windows.LookupSID(c.Domain, c.Username)
	if err != nil || sid.String() != c.SID {
		return nil, nil, fmt.Errorf("provisioned execution principal no longer matches")
	}
	owner, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil || owner.User.Sid.String() == c.SID {
		return nil, nil, fmt.Errorf("execution identity must differ from the Host")
	}
	pipeNames, handles, err := createWorkerPipes(owner.User.Sid.String(), c.SID)
	if err != nil {
		return nil, nil, err
	}
	var files []*os.File
	defer func() {
		if err != nil {
			for _, file := range files {
				_ = file.Close()
			}
		}
		for _, handle := range handles {
			if handle != 0 {
				_ = windows.CloseHandle(handle)
			}
		}
	}()
	username, _ := windows.UTF16PtrFromString(c.Username)
	domain, _ := windows.UTF16PtrFromString(c.Domain)
	password, err := windows.UTF16FromString(c.Password)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid execution credentials")
	}
	defer func() {
		for n := range password {
			password[n] = 0
		}
	}()
	executable, err := windows.UTF16PtrFromString(c.Executable)
	if err != nil {
		return nil, nil, err
	}
	command, err := windows.UTF16FromString(windows.ComposeCommandLine(append([]string{c.Executable}, pipeNames[:]...)))
	if err != nil {
		return nil, nil, err
	}
	// Bootstrap is independent of the task directory. Windows' logon launcher
	// accepts a shorter current directory than the filesystem tools can use.
	cwd, err := windows.UTF16PtrFromString(filepath.Dir(c.Executable))
	if err != nil {
		return nil, nil, err
	}
	// Reuse the established credential filter, not an account password or model
	// API credential in an argv/environment channel.
	environment := secrets.ProcessEnv()
	base := make([]string, 0, len(environment)+2)
	for _, entry := range environment {
		key, _, _ := strings.Cut(entry, "=")
		if !strings.EqualFold(key, "TEMP") && !strings.EqualFold(key, "TMP") {
			base = append(base, entry)
		}
	}
	environment = append(base, "TEMP="+cache, "TMP="+cache)
	var block []uint16
	for _, entry := range environment {
		value, err := windows.UTF16FromString(entry)
		if err != nil {
			return nil, nil, err
		}
		block = append(block, value...)
	}
	block = append(block, 0)
	if len(block) == 1 {
		block = append(block, 0)
	}
	startup := windows.StartupInfo{Cb: uint32(unsafe.Sizeof(windows.StartupInfo{})), Flags: windows.STARTF_USESHOWWINDOW, ShowWindow: windows.SW_HIDE}
	var process windows.ProcessInformation
	create := windows.NewLazySystemDLL("advapi32.dll").NewProc("CreateProcessWithLogonW")
	if ok, _, callErr := create.Call(uintptr(unsafe.Pointer(username)), uintptr(unsafe.Pointer(domain)), uintptr(unsafe.Pointer(&password[0])), 0,
		uintptr(unsafe.Pointer(executable)), uintptr(unsafe.Pointer(&command[0])), windows.CREATE_UNICODE_ENVIRONMENT|windows.CREATE_NO_WINDOW|windows.CREATE_SUSPENDED,
		uintptr(unsafe.Pointer(&block[0])), uintptr(unsafe.Pointer(cwd)), uintptr(unsafe.Pointer(&startup)), uintptr(unsafe.Pointer(&process))); ok == 0 {
		return nil, nil, fmt.Errorf("start execution identity: %w", callErr)
	}
	job := proc.AssignJobProcess(uintptr(process.Process))
	var once sync.Once
	stop = func() {
		once.Do(func() {
			if job != 0 {
				proc.FinishTracked(job)
			}
			_ = windows.TerminateProcess(process.Process, 1)
			_, _ = windows.WaitForSingleObject(process.Process, 10000)
			_ = windows.CloseHandle(process.Thread)
			_ = windows.CloseHandle(process.Process)
		})
	}
	cleanup := stop
	defer func() {
		if err != nil {
			cleanup()
		}
	}()
	var token windows.Token
	if err = windows.OpenProcessToken(process.Process, windows.TOKEN_QUERY, &token); err != nil {
		return nil, nil, fmt.Errorf("inspect execution identity: %w", err)
	}
	actual, identityErr := token.GetTokenUser()
	_ = token.Close()
	if identityErr != nil || actual.User.Sid.String() != c.SID {
		return nil, nil, fmt.Errorf("launched worker identity does not match the provisioned principal")
	}
	if job == 0 {
		return nil, nil, fmt.Errorf("execution worker process tracking unavailable")
	}
	if _, err = windows.ResumeThread(process.Thread); err != nil {
		return nil, nil, err
	}
	connecting, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for n, handle := range handles {
		if err = connectWorkerPipe(connecting, handle, process.ProcessId); err != nil {
			return nil, nil, err
		}
		files = append(files, os.NewFile(uintptr(handle), pipeNames[n]))
		handles[n] = 0
	}
	stream = &pipeStream{reader: files[1], writer: files[0]}
	return stream, stop, nil
}

// OpenWorkerPipes is the bootstrap endpoint. It exposes no Host credentials or
// filesystem broker to the worker; only its private execution stream.
func OpenWorkerPipes(input, output string) (stream io.ReadWriteCloser, err error) {
	var files []*os.File
	defer func() {
		if err != nil {
			for _, file := range files {
				_ = file.Close()
			}
		}
	}()
	for n, path := range []string{input, output} {
		prefix := `\\.\pipe\AIP-execution-`
		if len(path) < len(prefix)+48 || path[:len(prefix)] != prefix {
			return nil, fmt.Errorf("invalid worker pipe")
		}
		p, err := windows.UTF16PtrFromString(path)
		if err != nil {
			return nil, err
		}
		access := uint32(windows.GENERIC_READ)
		if n == 1 {
			access = windows.GENERIC_WRITE
		}
		handle, err := windows.CreateFile(p, access, 0, nil, windows.OPEN_EXISTING, 0, 0)
		if err != nil {
			return nil, err
		}
		files = append(files, os.NewFile(uintptr(handle), path))
	}
	return &pipeStream{reader: files[0], writer: files[1]}, nil
}
