; SPDX-License-Identifier: GPL-3.0-or-later
; Inno Setup script for the Relvia installer. Built by
; scripts/release/windows.ps1, which stages the files and passes:
;   /DAppVersion=1.2.3 /DStageDir=<folder with the .exe files and Qt>
;   /DOutDir=<output folder>
;
; Components: the app (GUI), the daemon, or both. Installs for the current
; user without asking for administrator rights, unless the user chooses
; to install for everyone.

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
AppPublisherURL=https://git.drakia.xyz/Relvia/relvia
AppSupportURL=https://git.drakia.xyz/Relvia/relvia/issues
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

[Files]
Source: "{#StageDir}\relvia-gui.exe"; DestDir: "{app}"; Components: gui; Flags: ignoreversion
Source: "{#StageDir}\qt\*"; DestDir: "{app}"; Components: gui; Flags: ignoreversion recursesubdirs createallsubdirs
Source: "{#StageDir}\relviad.exe"; DestDir: "{app}"; Components: daemon; Flags: ignoreversion
Source: "{#StageDir}\relvia.exe"; DestDir: "{app}"; Components: daemon; Flags: ignoreversion
Source: "{#StageDir}\LICENSE.txt"; DestDir: "{app}"; Flags: ignoreversion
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
    Tasks: autostartdaemon; Flags: uninsdeletevalue

[Run]
Filename: "{app}\relvia-gui.exe"; Description: "Open Relvia"; Components: gui; \
    Flags: nowait postinstall skipifsilent
Filename: "{app}\relviad.exe"; Parameters: "-quiet"; Description: "Start the Relvia daemon"; \
    Components: daemon and not gui; Flags: nowait postinstall skipifsilent runhidden

[UninstallRun]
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

// Stops a running daemon (and app) before files are replaced.
function PrepareToInstall(var NeedsRestart: Boolean): String;
var
  Code: Integer;
begin
  Result := '';
  if FileExists(ExpandConstant('{app}\relvia.exe')) then
    Exec(ExpandConstant('{app}\relvia.exe'), 'shutdown', '', SW_HIDE, ewWaitUntilTerminated, Code);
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
  if (CurStep = ssPostInstall) and WizardIsTaskSelected('path') then
    AddToPath(ExpandConstant('{app}'));
end;

procedure CurUninstallStepChanged(CurUninstallStep: TUninstallStep);
begin
  if CurUninstallStep = usUninstall then
    RemoveFromPath(ExpandConstant('{app}'));
end;
