; Installer of Optimus Sentinel, for Inno Setup 7.1 or later. build.ps1 compiles it:
;   ISCC /DAppVersion=0.1.0 /DBuildDir=<folder with the programs> setup.iss
;
; An existing service keeps running until all new files are in place next to the old
; ones. Only then, after the installation itself, ReplaceService removes it, changes
; the files over and installs the new one. Whatever fails before that point leaves the
; old service alone; whatever fails after it is undone by Recover.

#ifndef AppVersion
  #error AppVersion is missing, use build.ps1
#endif
#ifndef BuildDir
  #error BuildDir is missing, use build.ps1
#endif

[Setup]
AppId=OptimusSentinel
AppName=Optimus Sentinel
AppVersion={#AppVersion}
AppPublisher=Optimus Sentinel
VersionInfoVersion={#AppVersion}
VersionInfoDescription=Pemasangan Optimus Sentinel
SetupArchitecture=x64
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
MinVersion=10.0
PrivilegesRequired=admin
; Only here can no user change the program that runs as SYSTEM. CheckFolder refuses /DIR.
DefaultDirName={autopf}\OptimusSentinel
DisableDirPage=yes
UsePreviousAppDir=no
AlwaysShowDirOnReadyPage=yes
DisableProgramGroupPage=yes
AllowCancelDuringInstall=no
; sentineld closes the programs itself: in all sessions, and only those of this folder.
CloseApplications=no
RestartApplications=no
SetupMutex=Global\OptimusSentinelSetup
SetupLogging=yes
UninstallDisplayName=Optimus Sentinel
UninstallDisplayIcon={app}\sentinel.exe
ShowLanguageDialog=no
WizardStyle=modern
Compression=lzma2
SolidCompression=yes
OutputBaseFilename=OptimusSentinel-Setup-{#AppVersion}

[Languages]
Name: "id"; MessagesFile: "compiler:Default.isl,Indonesian.isl"

[Files]
Source: "{#BuildDir}\sentineld.exe"; DestDir: "{app}"; DestName: "{code:Target|sentineld}"; Flags: ignoreversion
Source: "{#BuildDir}\sentinel.exe"; DestDir: "{app}"; DestName: "{code:Target|sentinel}"; Flags: ignoreversion
Source: "{#BuildDir}\LISENSI-PIHAK-KETIGA.txt"; DestDir: "{app}"; Flags: ignoreversion

[Icons]
Name: "{commonprograms}\Optimus Sentinel"; Filename: "{app}\sentinel.exe"; WorkingDir: "{app}"
Name: "{commonstartup}\Optimus Sentinel"; Filename: "{app}\sentinel.exe"; Parameters: "tray"; WorkingDir: "{app}"

[Run]
Filename: "{app}\sentinel.exe"; WorkingDir: "{app}"; Description: "Buka Optimus Sentinel"; Flags: postinstall nowait skipifsilent runasoriginaluser; Check: Succeeded

[UninstallDelete]
; The names after the files were changed over, which the uninstall log does not know.
Type: files; Name: "{app}\sentineld.exe"
Type: files; Name: "{app}\sentinel.exe"
Type: files; Name: "{app}\sentineld.old.exe"
Type: files; Name: "{app}\sentinel.old.exe"

[Code]
const
  ServiceName = 'OptimusSentinel';
  ServiceKey = 'SYSTEM\CurrentControlSet\Services\OptimusSentinel';
  FailedExitCode = 10;

  { Of ServiceState, besides the values that Windows uses. }
  StateAbsent = 0;
  StateStopped = 1;
  StateRunning = 4;
  StateUnknown = -1;

  SC_MANAGER_CONNECT = 1;
  SERVICE_QUERY_STATUS = 4;
  SERVICE_START = $10;
  ERROR_SERVICE_DOES_NOT_EXIST = 1060;

type
  TServiceStatus = record
    ServiceType, CurrentState, ControlsAccepted, Win32ExitCode, ServiceSpecificExitCode, CheckPoint, WaitHint: DWORD;
  end;

function OpenSCManager(Machine, Database: NativeInt; Access: DWORD): THandle;
external 'OpenSCManagerW@advapi32.dll stdcall';
function OpenService(Manager: THandle; Name: String; Access: DWORD): THandle;
external 'OpenServiceW@advapi32.dll stdcall';
function QueryServiceStatus(Service: THandle; var Status: TServiceStatus): BOOL;
external 'QueryServiceStatus@advapi32.dll stdcall';
function StartService(Service: THandle; Count: DWORD; Args: NativeInt): BOOL;
external 'StartServiceW@advapi32.dll stdcall';
function CloseServiceHandle(Handle: THandle): BOOL;
external 'CloseServiceHandle@advapi32.dll stdcall';

var
  { What PrepareToInstall found. }
  HadService, HadData, UseData: Boolean;
  ServiceTarget, AppTarget: String;

  Account: String; { who may read the API token, from precheck }
  Failure: String; { why the new version does not run; empty after a success }
  State: String;   { what that means for the user }

{ ServiceState can also start the service, if it is stopped. }
function ServiceState(const Start: Boolean): Integer;
var
  Manager, Service: THandle;
  Status: TServiceStatus;
  Access: DWORD;
begin
  Result := StateUnknown;
  Manager := OpenSCManager(0, 0, SC_MANAGER_CONNECT);
  if Manager = 0 then
    Exit;
  try
    Access := SERVICE_QUERY_STATUS;
    if Start then
      Access := Access or SERVICE_START;
    Service := OpenService(Manager, ServiceName, Access);
    if Service = 0 then begin
      if (DLLGetLastError = ERROR_SERVICE_DOES_NOT_EXIST) or not RegKeyExists(HKLM64, ServiceKey) then
        Result := StateAbsent;
      Exit;
    end;
    try
      if QueryServiceStatus(Service, Status) then
        Result := Status.CurrentState;
      if Start and (Result = StateStopped) then
        StartService(Service, 0, 0);
    finally
      CloseServiceHandle(Service);
    end;
  finally
    CloseServiceHandle(Manager);
  end;
end;

{ A deleted service stays until every program has closed its handles to it. }
function ServiceGone: Boolean;
var
  I: Integer;
begin
  for I := 1 to 60 do begin
    Result := ServiceState(False) = StateAbsent;
    if Result then
      Exit;
    Sleep(500);
  end;
end;

{ Stopping takes up to 30 seconds and starting up to 60. }
procedure StartAgain;
var
  I, Now: Integer;
begin
  for I := 1 to 90 do begin
    Now := ServiceState(True);
    if (Now = StateRunning) or (Now = StateAbsent) or RegValueExists(HKLM64, ServiceKey, 'DeleteFlag') then
      Exit;
    Sleep(1000);
  end;
end;

{ Returns the program of the service, if that is not the one in the folder of this
  installer but does exist. }
function ForeignProgram: String;
var
  I: Integer;
begin
  if not RegQueryStringValue(HKLM64, ServiceKey, 'ImagePath', Result) then
    Result := '';
  if Copy(Result, 1, 1) = '"' then begin
    Delete(Result, 1, 1);
    I := Pos('"', Result);
  end else
    I := Pos(' ', Result);
  if I > 0 then
    Result := Copy(Result, 1, I - 1);
  if SameText(Result, ExpandConstant('{app}\sentineld.exe')) or not FileExists(Result) then
    Result := '';
end;

function DataDir: String;
begin
  Result := ExpandConstant('{commonappdata}\OptimusSentinel');
end;

{ Text is what the program wrote. It never contains secrets. }
function Sentineld(const Exe, Params: String; var Text: String): Boolean;
var
  Output: TExecOutput;
  Code: Integer;
begin
  Text := '';
  Log('Menjalankan ' + Exe + ' ' + Params);
  try
    if ExecAndCaptureOutput(Exe, Params, ExpandConstant('{app}'), SW_SHOWNORMAL, ewWaitUntilTerminated, Code, Output) then begin
      Text := Trim(StringJoin(#13#10, Output.StdOut) + #13#10 + StringJoin(#13#10, Output.StdErr));
      Result := Code = 0;
      if not Result and (Text = '') then
        Text := Format('sentineld berhenti dengan kode %d.', [Code]);
    end else begin
      Result := False;
      Text := 'sentineld tidak bisa dijalankan: ' + SysErrorMessage(Code);
    end;
  except
    Result := False;
    Text := 'sentineld tidak bisa dijalankan: ' + GetExceptionMessage;
  end;
  Log(Text);
end;

{ The new files go next to those that are already there. }
procedure ChooseTargets;
var
  Dir: String;
begin
  Dir := ExpandConstant('{commonpf64}\OptimusSentinel\');
  ServiceTarget := 'sentineld.exe';
  if FileExists(Dir + ServiceTarget) then
    ServiceTarget := 'sentineld.new.exe';
  AppTarget := 'sentinel.exe';
  if FileExists(Dir + AppTarget) then
    AppTarget := 'sentinel.new.exe';
end;

function Target(Param: String): String;
begin
  if Param = 'sentineld' then
    Result := ServiceTarget
  else
    Result := AppTarget;
end;

function Succeeded: Boolean;
begin
  Result := Failure = '';
end;

function InitializeSetup: Boolean;
var
  Smartctl: String;
begin
  ChooseTargets;
  Smartctl := ExpandConstant('{commonpf64}\smartmontools\bin\smartctl.exe');
  Result := FileExists(Smartctl);
  if not Result then
    SuppressibleMsgBox('smartmontools belum terpasang. Optimus Sentinel membutuhkannya untuk membaca kesehatan drive.' + #13#10#13#10 +
      'File yang dicari:' + #13#10 + Smartctl + #13#10#13#10 +
      'Unduh smartmontools untuk Windows dari https://www.smartmontools.org, pasang di lokasi bawaannya, ' +
      'lalu jalankan lagi installer ini. Tidak ada yang diubah.', mbCriticalError, MB_OK, IDOK);
end;

{ Nothing is changed here. A text that is not empty ends the installation. }
function PrepareToInstall(var NeedsRestart: Boolean): String;
var
  Found: Integer;
begin
  Result := '';
  if not SameText(ExpandConstant('{app}'), ExpandConstant('{commonpf64}\OptimusSentinel')) then begin
    Result := 'Optimus Sentinel hanya bisa dipasang di ' + ExpandConstant('{commonpf64}\OptimusSentinel') + '.';
    Exit;
  end;
  ChooseTargets;
  Found := ServiceState(False);
  if Found = StateUnknown then begin
    Result := 'Keadaan service Optimus Sentinel tidak bisa dibaca. Tidak ada yang diubah.';
    Exit;
  end;
  HadService := Found <> StateAbsent;
  HadData := DirExists(DataDir);
  UseData := HadService;
  if HadService then begin
    if RegValueExists(HKLM64, ServiceKey, 'DeleteFlag') then
      Result := 'Windows belum selesai menghapus service Optimus Sentinel yang lama. ' +
        'Tutup jendela Services dan Task Manager, atau restart komputer, lalu jalankan lagi installer ini.'
    else if ForeignProgram <> '' then
      Result := 'Service Optimus Sentinel sudah terpasang dari lokasi lain:' + #13#10 + ForeignProgram + #13#10#13#10 +
        'Tidak ada yang diubah, dan service itu tetap seperti semula. Untuk memakai installer ini, jalankan dulu ' +
        'perintah uninstall dari program tersebut di terminal Administrator.';
    Exit;
  end;
  if HadData then begin
    { Without this, /SILENT alone would still show the question. }
    if not WizardSilent then
      UseData := SuppressibleMsgBox('Pakai data lama di ' + DataDir + '?' + #13#10#13#10 +
        'Folder itu berisi histori dan pengaturan, tetapi service Optimus Sentinel tidak terpasang. Pilih Ya hanya bila ' +
        'folder itu memang dari pemasangan Anda sebelumnya. Program tidak bisa memastikan siapa yang membuatnya.' + #13#10#13#10 +
        'Bila Anda memilih Tidak, pemasangan dibatalkan.', mbConfirmation, MB_YESNO or MB_DEFBUTTON2, IDNO) = IDYES;
    if not UseData then
      Result := 'Pemasangan dibatalkan, karena sudah ada folder data di ' + DataDir + '. Tidak ada yang diubah.' + #13#10#13#10 +
        'Untuk memulai tanpa data lama, pindahkan atau hapus folder itu, lalu jalankan lagi installer ini.';
  end;
end;

{ Windows allows a program to be renamed while it runs, but a virus scanner may keep
  it from that for a moment. }
function Rename(const OldName, NewName: String): Boolean;
var
  I: Integer;
begin
  for I := 1 to 20 do begin
    Result := RenameFile(OldName, NewName);
    if Result then
      Exit;
    Sleep(500);
  end;
  Log('Tidak bisa mengganti nama ' + OldName);
end;

{ A program that has just ended may still be in use for a moment. }
function Remove(const Name: String): Boolean;
var
  I: Integer;
begin
  for I := 1 to 30 do begin
    Result := not FileExists(Name) or DeleteFile(Name);
    if Result then
      Exit;
    Sleep(500);
  end;
  Log('Tidak bisa menghapus ' + Name);
end;

{ Staged is false if the new file could be put in its place at once. }
function SwapIn(const Path: String; const Staged: Boolean): Boolean;
begin
  if not Staged then
    Result := Remove(Path + '.new.exe') { left by an earlier attempt }
  else
    Result := Rename(Path + '.exe', Path + '.old.exe') and Rename(Path + '.new.exe', Path + '.exe');
end;

{ The new program stays as .new.exe: the uninstaller needs commands that an old one
  may not have. }
procedure SwapOut(const Path: String);
begin
  if FileExists(Path + '.old.exe') then begin
    if FileExists(Path + '.exe') then
      Rename(Path + '.exe', Path + '.new.exe');
    Rename(Path + '.old.exe', Path + '.exe');
  end;
end;

{ Returns why it failed. Changed tells whether the old service may be gone. }
function ReplaceService(const App: String; var Changed: Boolean): String;
var
  NewExe, Text, Params: String;
begin
  NewExe := App + '\' + ServiceTarget;
  if HadService and not Sentineld(NewExe, 'precheck', Account) then begin
    Result := Account;
    Exit;
  end;
  if not (Remove(App + '\sentineld.old.exe') and Remove(App + '\sentinel.old.exe')) then begin
    Result := 'File dari pemasangan sebelumnya masih dipakai: ' + App + '\*.old.exe';
    Exit;
  end;
  if not Sentineld(NewExe, 'close-app', Text) then begin
    Result := Text;
    Exit;
  end;

  if HadService then begin
    Changed := True;
    { The old program, or the new one if the old one was missing. }
    if not Sentineld(App + '\sentineld.exe', 'uninstall', Text) then begin
      Result := Text;
      Exit;
    end;
    if not ServiceGone then begin
      Result := 'Windows belum selesai menghapus service yang lama. Mungkin jendela Services atau Task Manager masih terbuka.';
      Exit;
    end;
  end;
  if not (SwapIn(App + '\sentineld', ServiceTarget <> 'sentineld.exe') and SwapIn(App + '\sentinel', AppTarget <> 'sentinel.exe')) then begin
    Result := 'File program di ' + App + ' tidak bisa diganti.';
    Exit;
  end;
  Params := 'install --session-user';
  if UseData then
    Params := Params + ' --use-existing-data';
  if Sentineld(App + '\sentineld.exe', Params, Text) then
    Result := ''
  else
    Result := Text;
end;

{ Brings the old version back, as far as possible. }
procedure Recover(const App: String);
var
  Text: String;
begin
  if FileExists(App + '\sentineld.old.exe') then begin
    if ServiceState(False) <> StateAbsent then
      Sentineld(App + '\sentineld.exe', 'uninstall', Text);
    ServiceGone;
  end;
  SwapOut(App + '\sentineld');
  SwapOut(App + '\sentinel');
  if ServiceState(False) <> StateAbsent then
    StartAgain
  else if ServiceTarget <> 'sentineld.exe' then
    Sentineld(App + '\sentineld.exe', 'install --user "' + Account + '" --use-existing-data', Text);
end;

procedure CurStepChanged(CurStep: TSetupStep);
var
  App: String;
  Changed: Boolean;
begin
  if CurStep <> ssPostInstall then
    Exit;
  App := ExpandConstant('{app}');
  WizardForm.StatusLabel.Caption := 'Memasang dan memulai service...';
  Changed := False;
  try
    Failure := ReplaceService(App, Changed);
  except
    Failure := GetExceptionMessage;
  end;
  if Failure = '' then begin
    Remove(App + '\sentineld.old.exe');
    Remove(App + '\sentinel.old.exe');
    Exit;
  end;

  if Changed then begin
    WizardForm.StatusLabel.Caption := 'Mengembalikan versi sebelumnya...';
    try
      Recover(App);
    except
      Log(GetExceptionMessage);
    end;
  end;
  if ServiceState(False) = StateRunning then
    State := 'Versi baru tidak terpasang. Service dari versi sebelumnya berjalan, jadi drive tetap dipantau.'
  else begin
    State := 'PERHATIAN: drive TIDAK dipantau sekarang, karena service Optimus Sentinel tidak berjalan.' + #13#10#13#10 +
      'Atasi sebab di atas atau restart komputer, lalu jalankan lagi installer ini.';
    if not HadService and not HadData and DirExists(DataDir) then
      State := State + ' Folder data sudah dibuat oleh pemasangan ini, jadi jawab Ya bila installer bertanya apakah data lama dipakai.';
  end;
  if Changed then
    State := State + #13#10#13#10 + 'Histori dan pengaturan tetap ada di ' + DataDir + '.';
  SuppressibleMsgBox('Service Optimus Sentinel versi {#AppVersion} tidak bisa dipasang.' + #13#10#13#10 + Failure + #13#10#13#10 + State,
    mbCriticalError, MB_OK, IDOK);
end;

procedure CurPageChanged(CurPageID: Integer);
begin
  if (CurPageID = wpFinished) and (Failure <> '') then begin
    WizardForm.FinishedHeadingLabel.Caption := 'Pemasangan gagal';
    WizardForm.FinishedLabel.Caption := State;
  end;
end;

function GetCustomSetupExitCode: Integer;
begin
  Result := 0;
  if Failure <> '' then
    Result := FailedExitCode;
end;

procedure RefuseUninstall(const Reason: String);
var
  Now: String;
begin
  Now := 'Service Optimus Sentinel tidak berjalan, jadi drive TIDAK dipantau sekarang.';
  if ServiceState(False) = StateRunning then
    Now := 'Service Optimus Sentinel masih berjalan.';
  SuppressibleMsgBox('Optimus Sentinel tidak dihapus.' + #13#10#13#10 + Reason + #13#10#13#10 + Now, mbCriticalError, MB_OK, IDOK);
  Abort;
end;

procedure AskAboutData(const Exe: String);
var
  Text: String;
begin
  if UninstallSilent or not DirExists(DataDir) then
    Exit;
  if SuppressibleMsgBox('Hapus juga histori dan pengaturan?' + #13#10#13#10 +
    'Bila Ya, folder ' + DataDir + ' dihapus beserta seluruh isinya, dan itu tidak bisa dibatalkan. ' +
    'Bila Tidak, folder itu dibiarkan dan bisa dipakai lagi oleh pemasangan berikutnya.' + #13#10#13#10 +
    'Catatan notifikasi dan berkas jendela tiap pengguna di %LOCALAPPDATA%\OptimusSentinel tidak ikut dihapus.',
    mbConfirmation, MB_YESNO or MB_DEFBUTTON2, IDNO) <> IDYES then
    Exit;
  if not Sentineld(Exe, 'delete-data --yes', Text) then
    SuppressibleMsgBox('Folder data tidak dihapus, atau tidak seluruhnya. Periksa sendiri ' + DataDir + '.' + #13#10#13#10 + Text,
      mbError, MB_OK, IDOK);
end;

procedure CurUninstallStepChanged(CurUninstallStep: TUninstallStep);
var
  App, Exe, Text: String;
  Present: Boolean;
begin
  if CurUninstallStep <> usUninstall then
    Exit;
  App := ExpandConstant('{app}');
  Exe := App + '\sentineld.new.exe';
  if not FileExists(Exe) then
    Exe := App + '\sentineld.exe';
  Present := (ServiceState(False) <> StateAbsent) and (ForeignProgram = '');
  if not FileExists(Exe) then begin
    if Present then
      RefuseUninstall('File ' + Exe + ' tidak ada, padahal dibutuhkan untuk menghapus service. Jalankan dulu installer Optimus Sentinel lagi.');
    Exit;
  end;
  if not Sentineld(Exe, 'close-app', Text) then
    RefuseUninstall(Text);
  if Present and not Sentineld(Exe, 'uninstall', Text) then begin
    StartAgain;
    RefuseUninstall(Text);
  end;
  AskAboutData(Exe);
  Remove(App + '\sentineld.exe');
  Remove(App + '\sentineld.new.exe');
  Remove(App + '\sentinel.exe');
end;
