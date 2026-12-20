// SPDX-License-Identifier: GPL-3.0-or-later

//go:build windows

package winsvc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

// Home returns the service's home folder, %ProgramData%\Relvia: its
// config, data and logs (the daemon's --home).
func Home() (string, error) {
	pd, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	if err != nil {
		return "", fmt.Errorf("find ProgramData: %w", err)
	}
	return filepath.Join(pd, Name), nil
}

// DownloadDir is the service's download folder until another is chosen.
// Unlike the rest of home, members of Group can read and change it.
func DownloadDir(home string) string { return filepath.Join(home, "Downloads") }

// IsService reports whether the process was started by the service
// manager.
func IsService() (bool, error) { return svc.IsWindowsService() }

// Run runs body as the service Name and returns when it has stopped. The
// context passed to body is cancelled when the service manager asks the
// service to stop, or Windows shuts down.
func Run(body func(ctx context.Context) error) error {
	h := &handler{body: body}
	if err := svc.Run(Name, h); err != nil {
		return err
	}
	return h.err
}

type handler struct {
	body func(ctx context.Context) error
	err  error
}

func (h *handler) Execute(_ []string, req <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- h.body(ctx) }()
	status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for {
		select {
		case err := <-done:
			if err != nil && ctx.Err() == nil {
				// A service-specific exit code: the service manager's
				// recovery actions restart it.
				h.err = err
				return true, 1
			}
			return false, 0
		case c := <-req:
			switch c.Cmd {
			case svc.Interrogate:
				status <- c.CurrentStatus
			case svc.Stop, svc.Shutdown:
				status <- svc.Status{State: svc.StopPending, WaitHint: 30_000}
				cancel()
			}
		}
	}
}

// InstallOptions configure Install.
type InstallOptions struct {
	// Exe is the daemon to run; the running executable when empty.
	Exe string
	// User is the account that may control the service; the user running
	// Install when empty.
	User string
}

// Install registers and starts the service, creates Group with only the
// user in it, and secures the service's folders. It needs administrator
// rights. logf reports what was done.
func Install(o InstallOptions, logf func(format string, args ...any)) error {
	exe := o.Exe
	if exe == "" {
		var err error
		if exe, err = os.Executable(); err != nil {
			return err
		}
	}
	if exe, err := filepath.Abs(exe); err == nil {
		o.Exe = exe
	}
	user, userName, err := resolveUser(o.User)
	if err != nil {
		return err
	}
	m, err := connectManager()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	if s, err := m.OpenService(Name); err == nil {
		s.Close()
		return fmt.Errorf("the %s service is already installed", Name)
	}

	created, err := createGroup()
	if err != nil {
		return err
	}
	if created {
		logf("created the local group %q", Group)
	} else {
		logf("the local group %q exists already; its members keep their access", Group)
	}
	if err := addMember(user); err != nil && !errors.Is(err, errAlreadyMember) {
		return fmt.Errorf("add %s to %q: %w", userName, Group, err)
	}
	logf("%s may control the service", userName)

	home, err := Home()
	if err != nil {
		return err
	}
	group, err := GroupSID()
	if err != nil {
		return err
	}
	if err := secureDirs(home, group); err != nil {
		return err
	}
	logf("data folder %s, downloads in %s", home, DownloadDir(home))

	s, err := m.CreateService(Name, o.Exe, mgr.Config{
		DisplayName:      DisplayName,
		Description:      Description,
		StartType:        mgr.StartAutomatic,
		DelayedAutoStart: true,
		ServiceStartName: Account,
		SidType:          windows.SERVICE_SID_TYPE_UNRESTRICTED,
	}, "service", "run")
	if err != nil {
		return fmt.Errorf("create the service: %w", err)
	}
	defer s.Close()
	err = s.SetRecoveryActions([]mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: 5 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 30 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 2 * time.Minute},
	}, uint32((24 * time.Hour).Seconds()))
	if err == nil {
		err = s.SetRecoveryActionsOnNonCrashFailures(true)
	}
	if err != nil {
		logf("warning: couldn't set the service's recovery actions: %v", err)
	}
	logf("installed the %s service (runs as %s)", Name, Account)
	if err := s.Start(); err != nil {
		return fmt.Errorf("start the service: %w", err)
	}
	logf("started the service")
	return nil
}

// Uninstall stops and removes the service and deletes Group. The data
// folder is kept: it holds the identity.
func Uninstall(logf func(format string, args ...any)) error {
	m, err := connectManager()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(Name)
	if err != nil {
		return fmt.Errorf("the %s service isn't installed: %w", Name, err)
	}
	defer s.Close()
	if err := stopService(s); err != nil {
		return err
	}
	if err := s.Delete(); err != nil {
		return fmt.Errorf("remove the service: %w", err)
	}
	logf("removed the %s service", Name)
	if err := deleteGroup(); err != nil {
		return err
	}
	logf("deleted the local group %q", Group)
	if home, err := Home(); err == nil {
		logf("kept the data folder %s (it holds the identity); delete it to start afresh", home)
	}
	return nil
}

func stopService(s *mgr.Service) error {
	st, err := s.Query()
	if err != nil {
		return fmt.Errorf("query the service: %w", err)
	}
	if st.State == svc.Stopped {
		return nil
	}
	if st.State != svc.StopPending {
		if _, err := s.Control(svc.Stop); err != nil {
			return fmt.Errorf("stop the service: %w", err)
		}
	}
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); {
		time.Sleep(300 * time.Millisecond)
		if st, err = s.Query(); err != nil {
			return fmt.Errorf("query the service: %w", err)
		}
		if st.State == svc.Stopped {
			return nil
		}
	}
	return errors.New("the service didn't stop within a minute")
}

func connectManager() (*mgr.Mgr, error) {
	m, err := mgr.Connect()
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return nil, errors.New("this needs administrator rights: run it from an elevated prompt")
	}
	if err != nil {
		return nil, fmt.Errorf("connect to the service manager: %w", err)
	}
	return m, nil
}

// secureDirs creates home and its download folder. Only SYSTEM,
// Administrators and the service can use home; members of group may list
// it, to reach the download folder, which they may read and change.
func secureDirs(home, group string) error {
	downloads := DownloadDir(home)
	if err := os.MkdirAll(downloads, 0o755); err != nil {
		return err
	}
	service := ServiceSID(Name)
	// 0x1200a9: read and execute (list the folder), this folder only.
	if err := setDACL(home, fmt.Sprintf("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;%s)(A;;0x1200a9;;;%s)",
		service, group), true); err != nil {
		return fmt.Errorf("secure %s: %w", home, err)
	}
	// 0x1301bf: modify, inherited by everything in it; plus what home
	// passes down.
	if err := setDACL(downloads, fmt.Sprintf("D:(A;OICI;0x1301bf;;;%s)", group), false); err != nil {
		return fmt.Errorf("secure %s: %w", downloads, err)
	}
	return nil
}

func setDACL(path, sddl string, protected bool) error {
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	info := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION)
	if protected {
		info |= windows.PROTECTED_DACL_SECURITY_INFORMATION
	} else {
		info |= windows.UNPROTECTED_DACL_SECURITY_INFORMATION
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, info, nil, nil, dacl, nil)
}

// GroupSID returns the SID of Group, or an error if it doesn't exist.
func GroupSID() (string, error) {
	sid, _, typ, err := windows.LookupSID("", Group)
	if err != nil {
		return "", fmt.Errorf("the local group %q doesn't exist (reinstall the service): %w", Group, err)
	}
	if typ != windows.SidTypeAlias && typ != windows.SidTypeGroup {
		return "", fmt.Errorf("%q is not a group", Group)
	}
	return sid.String(), nil
}

// AllowUser adds an account to Group and returns its full name.
func AllowUser(account string) (string, error) {
	sid, name, err := resolveUser(account)
	if err != nil {
		return "", err
	}
	if err := addMember(sid); err != nil {
		return name, err
	}
	return name, nil
}

// DenyUser removes an account from Group and returns its full name.
func DenyUser(account string) (string, error) {
	sid, name, err := resolveUser(account)
	if err != nil {
		return "", err
	}
	if err := removeMember(sid); err != nil {
		return name, err
	}
	return name, nil
}

// CurrentUser returns DOMAIN\name of the user running this process.
func CurrentUser() (string, error) {
	_, name, err := resolveUser("")
	return name, err
}

// resolveUser returns the SID and DOMAIN\name of an account, or of the
// current user when account is empty.
func resolveUser(account string) (*windows.SID, string, error) {
	var sid *windows.SID
	if account == "" {
		u, err := windows.GetCurrentProcessToken().GetTokenUser()
		if err != nil {
			return nil, "", fmt.Errorf("current user: %w", err)
		}
		sid = u.User.Sid
	} else {
		s, _, typ, err := windows.LookupSID("", account)
		if err != nil {
			return nil, "", fmt.Errorf("no account %q: %w", account, err)
		}
		if typ != windows.SidTypeUser {
			return nil, "", fmt.Errorf("%q is not a user account", account)
		}
		sid = s
	}
	name, domain, _, err := sid.LookupAccount("")
	if err != nil {
		return sid, sid.String(), nil
	}
	return sid, domain + `\` + name, nil
}

// Group management through netapi32.

var (
	netapi32                    = windows.NewLazySystemDLL("netapi32.dll")
	procNetLocalGroupAdd        = netapi32.NewProc("NetLocalGroupAdd")
	procNetLocalGroupDel        = netapi32.NewProc("NetLocalGroupDel")
	procNetLocalGroupAddMembers = netapi32.NewProc("NetLocalGroupAddMembers")
	procNetLocalGroupDelMembers = netapi32.NewProc("NetLocalGroupDelMembers")
	procNetLocalGroupGetMembers = netapi32.NewProc("NetLocalGroupGetMembers")
)

const (
	errNoSuchAlias       = 1376 // ERROR_NO_SUCH_ALIAS
	errMemberNotInAlias  = 1377 // ERROR_MEMBER_NOT_IN_ALIAS
	errMemberInAlias     = 1378 // ERROR_MEMBER_IN_ALIAS
	errAliasExists       = 1379 // ERROR_ALIAS_EXISTS
	nerrGroupNotFound    = 2220 // NERR_GroupNotFound
	nerrGroupExists      = 2223 // NERR_GroupExists
	maxPreferredLength   = 0xFFFFFFFF
	localGroupInfoLevel1 = 1
)

var (
	errAlreadyMember = errors.New("already a member")
	errNotMember     = errors.New("not a member")
	// ErrNoGroup means Group doesn't exist: the service isn't installed.
	ErrNoGroup = fmt.Errorf("the local group %q doesn't exist: is the service installed?", Group)
)

// IsAlreadyMember and IsNotMember tell AllowUser's and DenyUser's
// harmless failures apart.
func IsAlreadyMember(err error) bool { return errors.Is(err, errAlreadyMember) }
func IsNotMember(err error) bool     { return errors.Is(err, errNotMember) }

func netErr(r uintptr) error {
	switch r {
	case 0:
		return nil
	case uintptr(windows.ERROR_ACCESS_DENIED):
		return errors.New("access denied: this needs administrator rights")
	case errNoSuchAlias, nerrGroupNotFound:
		return ErrNoGroup
	case errMemberInAlias:
		return errAlreadyMember
	case errMemberNotInAlias:
		return errNotMember
	}
	return syscall.Errno(r)
}

func groupName() *uint16 {
	p, _ := windows.UTF16PtrFromString(Group)
	return p
}

// createGroup creates Group; created is false if it already existed.
func createGroup() (created bool, err error) {
	comment, _ := windows.UTF16PtrFromString(GroupComment)
	info := struct{ name, comment *uint16 }{groupName(), comment}
	r, _, _ := procNetLocalGroupAdd.Call(0, localGroupInfoLevel1, uintptr(unsafe.Pointer(&info)), 0)
	switch r {
	case errAliasExists, nerrGroupExists:
		return false, nil
	}
	if err := netErr(r); err != nil {
		return false, fmt.Errorf("create the local group %q: %w", Group, err)
	}
	return true, nil
}

func deleteGroup() error {
	r, _, _ := procNetLocalGroupDel.Call(0, uintptr(unsafe.Pointer(groupName())))
	if err := netErr(r); err != nil && !errors.Is(err, ErrNoGroup) {
		return fmt.Errorf("delete the local group %q: %w", Group, err)
	}
	return nil
}

func addMember(sid *windows.SID) error {
	info := struct{ sid *windows.SID }{sid}
	r, _, _ := procNetLocalGroupAddMembers.Call(0, uintptr(unsafe.Pointer(groupName())), 0, uintptr(unsafe.Pointer(&info)), 1)
	return netErr(r)
}

func removeMember(sid *windows.SID) error {
	info := struct{ sid *windows.SID }{sid}
	r, _, _ := procNetLocalGroupDelMembers.Call(0, uintptr(unsafe.Pointer(groupName())), 0, uintptr(unsafe.Pointer(&info)), 1)
	return netErr(r)
}

// Members lists Group's members as DOMAIN\name.
func Members() ([]string, error) {
	var (
		buf         *byte
		read, total uint32
		resume      uintptr
		names       []string
		infoLevel3  = 3
	)
	r, _, _ := procNetLocalGroupGetMembers.Call(0, uintptr(unsafe.Pointer(groupName())), uintptr(infoLevel3),
		uintptr(unsafe.Pointer(&buf)), maxPreferredLength, uintptr(unsafe.Pointer(&read)),
		uintptr(unsafe.Pointer(&total)), uintptr(unsafe.Pointer(&resume)))
	if buf != nil {
		defer windows.NetApiBufferFree(buf)
	}
	if err := netErr(r); err != nil {
		return nil, err
	}
	for _, m := range unsafe.Slice((**uint16)(unsafe.Pointer(buf)), read) {
		names = append(names, windows.UTF16PtrToString(m))
	}
	return names, nil
}
