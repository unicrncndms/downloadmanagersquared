package winutil

import (
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// launch is how the engine opens a page.
type launch int

const (
	launchExe     launch = iota // start the browser's exe with the URL
	launchDefault               // let Windows open the URL in the default browser
)

// browserLaunch picks how to open pages given the exe of the browser the
// extension runs in ("" if unknown). Store apps inside a package under
// \WindowsApps\ can't be started by path; their aliases in the user's
// Microsoft\WindowsApps folder can.
func browserLaunch(exe string) launch {
	lower := strings.ToLower(exe)
	switch {
	case !LocalAbs(exe): // empty, relative, UNC or a leading dash: never started by path
		return launchDefault
	case strings.HasSuffix(filepath.Dir(lower), `\microsoft\windowsapps`):
		return launchExe
	case strings.Contains(lower, `\windowsapps\`):
		return launchDefault
	}
	return launchExe
}

// LocalAbs is whether p is a drive-letter absolute path (C:\...), not a UNC,
// device or relative one and not an option.
func LocalAbs(p string) bool {
	return len(p) >= 3 && p[1] == ':' && p[2] == '\\' && (p[0]|0x20) >= 'a' && (p[0]|0x20) <= 'z'
}

// pageURL is whether url is one a browser is started with: a web address or
// one of the browser's own pages, never an option such as --renderer-cmd-prefix.
func pageURL(url string) bool {
	for _, p := range []string{"https://", "http://", "about:", "chrome://"} {
		if strings.HasPrefix(url, p) {
			return true
		}
	}
	return false
}

// OpenBrowser opens url ("" just starts the browser) in the browser at exe:
// by its path, else with the default browser, else Firefox from its App Paths entry.
func OpenBrowser(exe, url string) error {
	if url != "" && !pageURL(url) {
		return errors.New("not a web address: " + url)
	}
	if browserLaunch(exe) == launchExe {
		cmd := exec.Command(exe)
		if url != "" {
			cmd.Args = append(cmd.Args, url)
		}
		if cmd.Start() == nil {
			go cmd.Wait()
			return nil
		}
	}
	if url != "" && ShellOpen(url) == nil {
		return nil
	}
	return startFirefox(url)
}

// OpenBrowserExact opens url in the browser at exe and in no other: where OpenBrowser falls back to the default
// browser or Firefox, this reports that the browser could not be started (a packaged browser has no exe to start).
func OpenBrowserExact(exe, url string) error {
	if !pageURL(url) {
		return errors.New("not a web address: " + url)
	}
	if browserLaunch(exe) != launchExe {
		return errors.New("this browser can't be started by its path")
	}
	cmd := exec.Command(exe, url)
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

// startFirefox starts Firefox as "start firefox" would find it (its App Paths
// entry), with url if not "". No shell is involved: a URL is never a command line.
func startFirefox(url string) error {
	//lint:ignore ST1005 shown to the user as is
	err := errors.New("Firefox is not registered")
	for _, root := range []registry.Key{registry.CURRENT_USER, registry.LOCAL_MACHINE} {
		exe := RegString(root, `Software\Microsoft\Windows\CurrentVersion\App Paths\firefox.exe`, "")
		if exe == "" {
			continue
		}
		cmd := exec.Command(exe)
		if url != "" {
			cmd.Args = append(cmd.Args, url)
		}
		if err = cmd.Start(); err == nil {
			go cmd.Wait()
			return nil
		}
	}
	return err
}

// ShellOpen opens a URL or file the way Explorer would.
func ShellOpen(target string) error {
	verb, _ := windows.UTF16PtrFromString("open")
	t, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, verb, t, nil, nil, windows.SW_SHOWNORMAL)
}

// BrowserProcess holds the browser process open while its PID is in use.
type BrowserProcess struct {
	Exe    string
	PID    uint32
	handle windows.Handle
}

func (p *BrowserProcess) Close() { windows.CloseHandle(p.handle) }

// OpenBrowserParent finds the process that started the host, skipping any
// cmd.exe in between (Chromium starts native hosts through one). A nonempty
// hostExe also verifies that the starting PID belongs to the expected host.
func OpenBrowserParent(hostPID uint32, hostExe string) (*BrowserProcess, error) {
	return openBrowserParent(hostPID, hostExe, 3)
}

func openBrowserParent(childPID uint32, childExe string, depth int) (*BrowserProcess, error) {
	child, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, childPID)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(child)
	if childExe != "" {
		if exe, err := processImage(child); err != nil || !strings.EqualFold(exe, childExe) {
			return nil, errors.New("pipe client is not the native host")
		}
	}
	pid, err := parentPID(childPID)
	if err != nil {
		return nil, err
	}
	parent, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return nil, err
	}
	// Windows keeps the recorded parent PID after exit. Reject a newer
	// process that inherited the PID before we could open it.
	var childStart, parentStart, exit, kernel, user windows.Filetime
	if windows.GetProcessTimes(child, &childStart, &exit, &kernel, &user) != nil ||
		windows.GetProcessTimes(parent, &parentStart, &exit, &kernel, &user) != nil ||
		parentStart.Nanoseconds() > childStart.Nanoseconds() {
		windows.CloseHandle(parent)
		return nil, errors.New("parent process could not be verified")
	}
	exe, err := processImage(parent)
	if err != nil {
		windows.CloseHandle(parent)
		return nil, err
	}
	if strings.EqualFold(filepath.Base(exe), "cmd.exe") {
		defer windows.CloseHandle(parent)
		if depth == 1 {
			return nil, errors.New("browser parent not found")
		}
		return openBrowserParent(pid, "", depth-1)
	}
	return &BrowserProcess{Exe: exe, PID: pid, handle: parent}, nil
}

func parentPID(pid uint32) (uint32, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(snap)
	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	for err = windows.Process32First(snap, &pe); err == nil; err = windows.Process32Next(snap, &pe) {
		if pe.ProcessID == pid {
			return pe.ParentProcessID, nil
		}
	}
	return 0, err
}

// ProcessImage is the path of the exe a process runs.
func ProcessImage(pid uint32) (string, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)
	return processImage(h)
}

func processImage(h windows.Handle) (string, error) {
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return "", err
	}
	return windows.UTF16ToString(buf[:n]), nil
}
