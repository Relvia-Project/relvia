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
	// SessionUser, instead of User, picks the user signed in to this
	// Windows session. An installer elevated with another account's
	// password runs as that account, not as the person installing.
	SessionUser bool
}

// Install registers and starts the service, creates Group with only the
// user in it, and secures the service's folders. On a service that is
// installed already (an upgrade) it updates the service and restarts it,
// and leaves the group's members alone. It needs administrator rights.
// logf reports what was done.
func Install(o InstallOptions, logf func(format string, args ...any)) error {
	exe := o.Exe
	if exe == "" {
		var err error
		if exe, err = os.Executable(); err != nil {
			return err
		}
	}
	exe, err := filepath.Abs(exe)
	if err != nil {
		return err
	}
	// The service runs whatever is at this path, with access to what
	// all of its users share.
	if err := checkNotWritable(exe); err != nil {
		return err
	}
	if err := checkNotWritable(filepath.Dir(exe)); err != nil {
		return err
	}
	account := o.User
	if o.SessionUser {
		if account, err = sessionUser(); err != nil {
			return err
		}
	}
	user, userName, err := resolveUser(account)
	if err != nil {
		return err
	}
	m, err := connectManager()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(Name)
	existing := err == nil
	if existing {
		defer s.Close()
	}

	created, err := createGroup()
	if err != nil {
		return err
	}
	switch {
	case created:
		logf("created the local group %q", Group)
	case existing:
		logf("the local group %q exists; its members are unchanged", Group)
	default:
		logf("the local group %q exists already; its members keep their access", Group)
	}
	if created || !existing {
		if err := addMember(user); err != nil && !errors.Is(err, errAlreadyMember) {
			return fmt.Errorf("add %s to %q: %w", userName, Group, err)
		}
		logf("%s may control the service", userName)
	}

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

	cfg := mgr.Config{
		DisplayName:      DisplayName,
		Description:      Description,
		StartType:        mgr.StartAutomatic,
		DelayedAutoStart: true,
		ServiceStartName: Account,
		SidType:          windows.SERVICE_SID_TYPE_UNRESTRICTED,
	}
	if existing {
		old, err := s.Config()
		if err != nil {
			return fmt.Errorf("read the service's settings: %w", err)
		}
		cfg.ServiceType = old.ServiceType
		cfg.ErrorControl = old.ErrorControl
		cfg.BinaryPathName = syscall.EscapeArg(exe) + " service run"
		if err := s.UpdateConfig(cfg); err != nil {
			return fmt.Errorf("update the service: %w", err)
		}
		logf("updated the %s service (runs %s as %s)", Name, exe, Account)
		// Restart it, so the new settings and program apply.
		if err := stopService(s); err != nil {
			return err
		}
	} else {
		if s, err = m.CreateService(Name, exe, cfg, "service", "run"); err != nil {
			return fmt.Errorf("create the service: %w", err)
		}
		defer s.Close()
		logf("installed the %s service (runs %s as %s)", Name, exe, Account)
	}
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
	if err := s.Start(); err != nil {
		return fmt.Errorf("start the service: %w", err)
	}
	logf("started the service")
	return nil
}

// Start starts the installed service.
func Start() error {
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
	if err := s.Start(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
		return fmt.Errorf("start the service: %w", err)
	}
	return nil
}

// Stop stops the installed service and waits until it has.
func Stop() error {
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
	return stopService(s)
}

// ErrNotInstalled is returned by Status when there is no service.
var ErrNotInstalled = fmt.Errorf("the %s service isn't installed", Name)

// Status describes the service's state ("running", "stopped", ...).
// Any user may ask.
func Status() (string, error) {
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return "", fmt.Errorf("connect to the service manager: %w", err)
	}
	defer windows.CloseServiceHandle(scm)
	name, _ := windows.UTF16PtrFromString(Name)
	h, err := windows.OpenService(scm, name, windows.SERVICE_QUERY_STATUS)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return "", ErrNotInstalled
	}
	if err != nil {
		return "", fmt.Errorf("open the service: %w", err)
	}
	defer windows.CloseServiceHandle(h)
	var st windows.SERVICE_STATUS
	if err := windows.QueryServiceStatus(h, &st); err != nil {
		return "", fmt.Errorf("query the service: %w", err)
	}
	switch svc.State(st.CurrentState) {
	case svc.Stopped:
		return "stopped", nil
	case svc.StartPending:
		return "starting", nil
	case svc.StopPending:
		return "stopping", nil
	case svc.Running:
		return "running", nil
	case svc.PausePending, svc.Paused, svc.ContinuePending:
		return "paused", nil
	}
	return fmt.Sprintf("state %d", st.CurrentState), nil
}

// Well-known groups that take in ordinary users: none may change the
// service's program or its folder.
var broadGroups = []string{
	"S-1-1-0",      // Everyone
	"S-1-5-11",     // Authenticated Users
	"S-1-5-32-545", // BUILTIN\Users
	"S-1-5-4",      // INTERACTIVE
}

var procGetEffectiveRightsFromAcl = windows.NewLazySystemDLL("advapi32.dll").NewProc("GetEffectiveRightsFromAclW")

// checkNotWritable refuses a file or folder that ordinary users may
// change, replace or put files under (as a folder created directly in C:\
// lets them).
func checkNotWritable(path string) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("read the permissions of %s: %w", path, err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("read the permissions of %s: %w", path, err)
	}
	if dacl == nil {
		return fmt.Errorf("%s has no access restrictions: install Relvia under Program Files", path)
	}
	risky := uint32(windows.WRITE_DAC | windows.WRITE_OWNER | windows.DELETE)
	if fi.IsDir() {
		const fileAddFile, fileAddSubdirectory, fileDeleteChild = 0x2, 0x4, 0x40
		risky |= fileAddFile | fileAddSubdirectory | fileDeleteChild
	} else {
		risky |= windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA
	}
	for _, g := range broadGroups {
		sid, err := windows.StringToSid(g)
		if err != nil {
			return err
		}
		t := windows.TRUSTEE{TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeType: windows.TRUSTEE_IS_WELL_KNOWN_GROUP,
			TrusteeValue: windows.TrusteeValueFromSID(sid)}
		var rights uint32
		if r, _, _ := procGetEffectiveRightsFromAcl.Call(uintptr(unsafe.Pointer(dacl)), uintptr(unsafe.Pointer(&t)),
			uintptr(unsafe.Pointer(&rights))); r != 0 {
			return fmt.Errorf("read the permissions of %s: %w", path, syscall.Errno(r))
		}
		if rights&risky != 0 {
			name, domain, _, _ := sid.LookupAccount("")
			if domain != "" {
				name = domain + `\` + name
			}
			return fmt.Errorf("%s may be changed by %s, so the service could be made to run something "+
				"else: install Relvia under Program Files", path, name)
		}
	}
	return nil
}

var (
	wtsapi32                        = windows.NewLazySystemDLL("wtsapi32.dll")
	procWTSQuerySessionInformationW = wtsapi32.NewProc("WTSQuerySessionInformationW")
	procWTSFreeMemory               = wtsapi32.NewProc("WTSFreeMemory")
)

// sessionUser returns DOMAIN\name of the user signed in to this process's
// Windows session.
func sessionUser() (string, error) {
	query := func(class uintptr) (string, error) {
		var buf *uint16
		var n uint32
		const currentSession = 0xFFFFFFFF // WTS_CURRENT_SESSION
		r, _, err := procWTSQuerySessionInformationW.Call(0, currentSession, class,
			uintptr(unsafe.Pointer(&buf)), uintptr(unsafe.Pointer(&n)))
		if r == 0 {
			return "", err
		}
		defer procWTSFreeMemory.Call(uintptr(unsafe.Pointer(buf)))
		return windows.UTF16PtrToString(buf), nil
	}
	const wtsUserName, wtsDomainName = 5, 7
	name, err := query(wtsUserName)
	if err != nil {
		return "", fmt.Errorf("find the user signed in to this session: %w", err)
	}
	if name == "" {
		return "", errors.New("nobody is signed in to this session: name the user with --user")
	}
	domain, err := query(wtsDomainName)
	if err != nil || domain == "" {
		return name, nil
	}
	return domain + `\` + name, nil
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
		return "", fmt.Errorf("the local group %q doesn't exist (install the service with \"relvia service install\"): %w", Group, err)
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
