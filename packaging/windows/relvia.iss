; SPDX-License-Identifier: GPL-3.0-or-later
; Inno Setup script for the Relvia installer. Built by
; scripts/release/windows.ps1, which stages the files and passes:
;   /DAppVersion=1.2.3 /DStageDir=<folder with the .exe files and Qt>
;   /DOutDir=<output folder>
;
; Components: the app (GUI), the daemon, or both. Installs for the current
; user without asking for administrator rights, unless the user chooses
; to install for everyone. Only then is the daemon offered as a Windows
; service: its program must be somewhere only
; administrators can change, and installing it needs their rights. The
; firewall rule is offered either way, and needs those rights for itself.

#ifndef AppVersion
  #define AppVersion "0.0.0"
#endif
#ifndef StageDir
  #define StageDir "..\out\win-stage"
#endif
#ifndef OutDir
  #define OutDir "..\out"
#endif

[Setup]
AppId={{D4EBD3C4-3051-4EF8-8C83-8B5884A07D75}
AppName=Relvia
AppVersion={#AppVersion}
AppPublisher=Relvia
AppPublisherURL=https://github.com/Relvia-Project/relvia
AppSupportURL=https://github.com/Relvia-Project/relvia/issues
DefaultDirName={autopf}\Relvia
DefaultGroupName=Relvia
DisableProgramGroupPage=yes
PrivilegesRequired=lowest
PrivilegesRequiredOverridesAllowed=dialog
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
MinVersion=10.0
WizardStyle=modern
SetupIconFile=..\icons\relvia.ico
UninstallDisplayIcon={app}\relvia-gui.exe
UninstallDisplayName=Relvia
OutputDir={#OutDir}
OutputBaseFilename=Relvia-{#AppVersion}-setup
Compression=lzma2/max
SolidCompression=yes
CloseApplications=yes
ChangesEnvironment=yes

[Types]
Name: "full"; Description: "App and daemon (recommended)"
Name: "app"; Description: "App only: control Relvia running on another computer"
Name: "daemon"; Description: "Daemon only: run Relvia here without the app"
Name: "custom"; Description: "Custom"; Flags: iscustom

[Components]
Name: "gui"; Description: "Relvia app"; Types: full app custom
Name: "daemon"; Description: "Relvia daemon and the relvia command-line tool"; Types: full daemon custom

[Tasks]
Name: "autostart"; Description: "Start Relvia when I sign in"; Components: gui
Name: "autostartdaemon"; Description: "Start the Relvia daemon when I sign in"; Components: daemon and not gui
Name: "desktopicon"; Description: "Create a desktop shortcut"; Components: gui; Flags: unchecked
Name: "path"; Description: "Add the relvia command to PATH"; Components: daemon; Flags: unchecked
; Windows Firewall rules are for the whole computer, so an install for one user
; asks for administrator rights for this alone (SetFirewallRule).
Name: "firewall"; Description: "Allow friends to connect through Windows Firewall (requires administrator rights)"; \
    Components: daemon; Check: not IsAdminInstallMode; Flags: unchecked
Name: "firewallall"; Description: "Allow friends to connect through Windows Firewall"; \
    Components: daemon; Check: IsAdminInstallMode
Name: "service"; Description: "Run the daemon as a Windows service"; Components: daemon; Check: IsAdminInstallMode; Flags: unchecked

[Files]
Source: "{#StageDir}\relvia-gui.exe"; DestDir: "{app}"; Components: gui; Flags: ignoreversion
Source: "{#StageDir}\qt\*"; DestDir: "{app}"; Components: gui; Flags: ignoreversion recursesubdirs createallsubdirs
Source: "{#StageDir}\relviad.exe"; DestDir: "{app}"; Components: daemon; Flags: ignoreversion
Source: "{#StageDir}\relvia.exe"; DestDir: "{app}"; Components: daemon; Flags: ignoreversion
Source: "{#StageDir}\LICENSE.txt"; DestDir: "{app}"; Flags: ignoreversion
; Third-party licenses of what each component includes (packaging/README.md).
Source: "{#StageDir}\licenses\relviad-relvia.txt"; DestDir: "{app}\licenses"; Components: daemon; Flags: ignoreversion
Source: "{#StageDir}\licenses\qt.txt"; DestDir: "{app}\licenses"; Components: gui; Flags: ignoreversion
Source: "{#StageDir}\licenses\mingw-runtime.txt"; DestDir: "{app}\licenses"; Components: gui; Flags: ignoreversion
Source: "{#StageDir}\headless.md"; DestDir: "{app}"; Components: daemon; Flags: ignoreversion

[Icons]
Name: "{autoprograms}\Relvia"; Filename: "{app}\relvia-gui.exe"; Components: gui
Name: "{autodesktop}\Relvia"; Filename: "{app}\relvia-gui.exe"; Tasks: desktopicon

[Registry]
; The same entry the app's "Start Relvia when I sign in" setting uses.
Root: HKCU; Subkey: "Software\Microsoft\Windows\CurrentVersion\Run"; ValueType: string; \
    ValueName: "Relvia"; ValueData: """{app}\relvia-gui.exe"" --minimized"; \
    Tasks: autostart; Flags: uninsdeletevalue
Root: HKCU; Subkey: "Software\Microsoft\Windows\CurrentVersion\Run"; ValueType: string; \
    ValueName: "Relvia Daemon"; ValueData: """{app}\relviad.exe"" -quiet"; \
    Tasks: autostartdaemon and not service; Flags: uninsdeletevalue

[Run]
; Not right after the service was set up: Windows lets the user use it
; only from their next sign-in (the finished page says so).
Filename: "{app}\relvia-gui.exe"; Description: "Open Relvia"; Components: gui; \
    Flags: nowait postinstall skipifsilent; Check: not ServiceIsNew
Filename: "{app}\relviad.exe"; Parameters: "-quiet"; Description: "Start the Relvia daemon"; \
    Components: daemon and not gui; Tasks: not service; Flags: nowait postinstall skipifsilent runhidden

[UninstallRun]
; Remove the Windows service and its group. Its data, with the identity,
; stays in %ProgramData%\Relvia.
Filename: "{app}\relvia.exe"; Parameters: "service uninstall"; Flags: runhidden waituntilterminated; \
    RunOnceId: "RemoveService"; Check: IsAdminInstallMode and ServiceExists
; Stop this user's daemon so its files can be removed.
Filename: "{app}\relvia.exe"; Parameters: "shutdown"; Flags: runhidden waituntilterminated; \
    RunOnceId: "StopDaemon"; Check: FileExists(ExpandConstant('{app}\relvia.exe'))

[UninstallDelete]
; Only the program folder: your identity, friends and settings in
; %APPDATA%\Relvia stay, so reinstalling keeps them.
Type: dirifempty; Name: "{app}"

[Code]
const
  EnvKey = 'Environment';
  // Where setup notes the program it added a firewall rule for.
  SetupKey = 'Software\Relvia\Setup';
  FirewallValue = 'FirewallProgram';
  FirewallRule = 'Relvia';

var
  // The service was set up by this run, not just updated.
  ServiceNew: Boolean;

// Runs the installed relvia command hidden and returns its exit code, or
// -1 if it couldn't run.
function RelviaCli(const Params: String): Integer;
begin
  if not FileExists(ExpandConstant('{app}\relvia.exe'))
     or not Exec(ExpandConstant('{app}\relvia.exe'), Params, '', SW_HIDE, ewWaitUntilTerminated, Result) then
    Result := -1;
end;

// Whether the Relvia service is installed. Versions without the service
// don't know the command, and answer no.
function ServiceExists: Boolean;
begin
  Result := RelviaCli('service status') = 0;
end;

function ServiceIsNew: Boolean;
begin
  Result := ServiceNew;
end;

// Stops a running daemon (and app) before files are replaced: this user's
// own, and the service, which install restarts afterwards.
function PrepareToInstall(var NeedsRestart: Boolean): String;
begin
  Result := '';
  RelviaCli('shutdown');
  if IsAdminInstallMode and ServiceExists then
    RelviaCli('service stop');
end;

// Sets up (or updates and restarts) the service when its task is chosen,
// and removes it when an upgrade leaves the task out. The user signed in
// to this session may control it: with another account's password, setup
// runs elevated as that account.
procedure UpdateService;
begin
  if not IsAdminInstallMode then
    exit;
  if WizardIsTaskSelected('service') then begin
    ServiceNew := not ServiceExists;
    if RelviaCli('service install --session-user') <> 0 then begin
      ServiceNew := False;
      SuppressibleMsgBox('Relvia couldn''t set up its Windows service. To see why, open a command ' +
        'prompt as administrator and run:' + #13#10#13#10 + '"' + ExpandConstant('{app}\relvia.exe') +
        '" service install', mbError, MB_OK, IDOK);
    end;
  end else if ServiceExists then
    RelviaCli('service uninstall');
end;

procedure CurPageChanged(CurPageID: Integer);
begin
  if (CurPageID = wpFinished) and ServiceNew then
    WizardForm.FinishedLabel.Caption := WizardForm.FinishedLabel.Caption + #13#10#13#10 +
      'The Relvia service is running. Windows lets you use it from your next sign-in: sign out ' +
      'of Windows and back in before you open Relvia.';
end;

// The program our firewall rule is for, as noted when it was added ('' if none).
function FirewallProgram: String;
begin
  if not RegQueryStringValue(HKA, SetupKey, FirewallValue, Result) then
    Result := '';
end;

// Whether a rule with our name exists. Reading rules needs no rights.
function FirewallRuleExists: Boolean;
var
  Code: Integer;
begin
  Result := Exec(ExpandConstant('{sys}\netsh.exe'),
    'advfirewall firewall show rule name="' + FirewallRule + '"', '', SW_HIDE, ewWaitUntilTerminated, Code)
    and (Code = 0);
end;

// Replaces every firewall rule for Prog with one that lets connections in,
// or with none. The old rules have to go: dismissing Windows' own prompt
// leaves rules that block the program, and those win over ours. As in the
// rules Windows makes, any port counts, since the user can change it. Both
// commands run in one elevated process, so Windows asks at most once.
function SetFirewallRule(const Prog: String; Allow: Boolean): Boolean;
var
  Netsh, Cmd: String;
  Code: Integer;
begin
  Netsh := '"' + ExpandConstant('{sys}\netsh.exe') + '" advfirewall firewall ';
  Cmd := Netsh + 'delete rule name=all dir=in program="' + Prog + '"';
  if Allow then
    Cmd := Cmd + ' & ' + Netsh + 'add rule name="' + FirewallRule + '" dir=in action=allow profile=any program="' +
      Prog + '" description="Lets friends connect to Relvia."';
  Result := ShellExec('runas', ExpandConstant('{sys}\cmd.exe'), '/D /S /C "' + Cmd + '"', '', SW_HIDE,
    ewWaitUntilTerminated, Code) and (FirewallRuleExists = Allow);
  if Result then begin
    if Allow then
      RegWriteStringValue(HKA, SetupKey, FirewallValue, Prog)
    else begin
      RegDeleteValue(HKA, SetupKey, FirewallValue);
      RegDeleteKeyIfEmpty(HKA, SetupKey);
    end;
  end;
end;

// Adds the firewall rule when its task is chosen, and removes ours when an
// upgrade leaves the task out. If the rule is there already, an upgrade
// doesn't ask for administrator rights again.
procedure UpdateFirewall;
var
  Prog: String;
begin
  Prog := ExpandConstant('{app}\relviad.exe');
  if WizardIsTaskSelected('firewall') or WizardIsTaskSelected('firewallall') then begin
    if (CompareText(FirewallProgram, Prog) = 0) and FirewallRuleExists then
      exit;
    if not SetFirewallRule(Prog, True) then
      SuppressibleMsgBox('Relvia is installed, but the Windows Firewall rule wasn''t added. If Windows asks ' +
        'whether to let relviad.exe through the firewall, allow it, or run setup again.', mbInformation,
        MB_OK, IDOK);
  end else if FirewallProgram <> '' then
    SetFirewallRule(FirewallProgram, False);
end;

function PathHas(const Path, Dir: String): Boolean;
begin
  Result := Pos(';' + Uppercase(Dir) + ';', ';' + Uppercase(Path) + ';') > 0;
end;

procedure AddToPath(const Dir: String);
var
  Path: String;
begin
  if not RegQueryStringValue(HKCU, EnvKey, 'Path', Path) then
    Path := '';
  if PathHas(Path, Dir) then
    exit;
  if (Path <> '') and (Copy(Path, Length(Path), 1) <> ';') then
    Path := Path + ';';
  RegWriteExpandStringValue(HKCU, EnvKey, 'Path', Path + Dir);
end;

procedure RemoveFromPath(const Dir: String);
var
  Path: String;
  P: Integer;
begin
  if not RegQueryStringValue(HKCU, EnvKey, 'Path', Path) then
    exit;
  Path := ';' + Path + ';';
  P := Pos(';' + Uppercase(Dir) + ';', Uppercase(Path));
  if P = 0 then
    exit;
  Delete(Path, P, Length(Dir) + 1);
  Path := Copy(Path, 2, Length(Path) - 2);
  RegWriteExpandStringValue(HKCU, EnvKey, 'Path', Path);
end;

procedure CurStepChanged(CurStep: TSetupStep);
begin
  if CurStep = ssPostInstall then begin
    if WizardIsTaskSelected('path') then
      AddToPath(ExpandConstant('{app}'));
    UpdateFirewall; // before anything starts the daemon, or Windows asks too
    UpdateService;
  end;
end;

procedure CurUninstallStepChanged(CurUninstallStep: TUninstallStep);
begin
  if CurUninstallStep = usUninstall then begin
    RemoveFromPath(ExpandConstant('{app}'));
    // A silent uninstall for one user can't ask for administrator rights.
    if (FirewallProgram <> '') and (IsAdminInstallMode or not UninstallSilent) then
      SetFirewallRule(FirewallProgram, False);
  end;
end;
