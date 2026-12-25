; Installer of Optimus Sentinel, for Inno Setup 7.1 or later. build.ps1 compiles it:
;   ISCC /DAppVersion=0.1.2 /DBuildDir=<folder with the programs> setup.iss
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

#define NoDatabase "Service berjalan tanpa database: dashboard, histori, dan notifikasi desktop tidak berfungsi. Hanya alert kritis yang dikirim, lewat webhook bila sudah diatur."
#define AppWasClosed "Jendela dan ikon notifikasi Optimus Sentinel sudah ditutup. Setelah service berjalan, buka lagi lewat Start Menu, Optimus Sentinel."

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
; Only here can no user change the program that runs as SYSTEM. PrepareToInstall refuses /DIR.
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

[Dirs]
; Also if the folder was made by hand.
Name: "{app}"; Flags: uninsalwaysuninstall

[Files]
Source: "{#BuildDir}\sentineld.exe"; DestDir: "{app}"; DestName: "{code:Target|sentineld}"; Flags: ignoreversion
Source: "{#BuildDir}\sentinel.exe"; DestDir: "{app}"; DestName: "{code:Target|sentinel}"; Flags: ignoreversion
Source: "{#BuildDir}\LISENSI-PIHAK-KETIGA.txt"; DestDir: "{app}"; Flags: ignoreversion

[Icons]
; Windows shows toasts of the tray only with this AppUserModelID, the AppID of internal/tray,
; and takes the name of the sender from the name of the shortcut. Only the shortcut that opens
; the window has it: Windows may start the program by this ID.
Name: "{commonprograms}\Optimus Sentinel"; Filename: "{app}\sentinel.exe"; WorkingDir: "{app}"; AppUserModelID: "OptimusSentinel.OptimusSentinel"
Name: "{commonstartup}\Optimus Sentinel"; Filename: "{app}\sentinel.exe"; Parameters: "tray"; WorkingDir: "{app}"

[Registry]
; A click on a toast opens an address of this scheme, the Scheme of internal/tray.
; Any website can do that too, so the command has no "%1": the program gets no address, and
; it ignores everything after "link" if one comes nevertheless. The tray compares the
; command with its own path, see linkOpensThis in cmd/sentinel.
Root: HKLM; Subkey: "Software\Classes\optimus-sentinel"; ValueType: string; ValueData: "URL:Optimus Sentinel"; Flags: uninsdeletekey
Root: HKLM; Subkey: "Software\Classes\optimus-sentinel"; ValueType: string; ValueName: "URL Protocol"; ValueData: ""
Root: HKLM; Subkey: "Software\Classes\optimus-sentinel\shell\open\command"; ValueType: string; ValueData: """{app}\sentinel.exe"" link"

[Run]
Filename: "{app}\sentinel.exe"; WorkingDir: "{app}"; Description: "Buka Optimus Sentinel"; Flags: postinstall nowait skipifsilent runasoriginaluser; Check: Succeeded

[UninstallDelete]
; The names after the files were changed over, which the uninstall log does not know.
Type: files; Name: "{app}\sentineld.exe"
Type: files; Name: "{app}\sentinel.exe"
Type: files; Name: "{app}\sentineld.old.exe"
Type: files; Name: "{app}\sentinel.old.exe"
Type: files; Name: "{app}\sentineld.del*.exe"
Type: files; Name: "{app}\sentinel.del*.exe"

[Code]
const
  ServiceName = 'OptimusSentinel';
  ServiceKey = 'SYSTEM\CurrentControlSet\Services\OptimusSentinel';
  SetupRuns = 'Global\OptimusSentinelSetup'; { as SetupMutex }

  FailedExitCode = 10;
  NoDatabaseExitCode = 11;

  { Of the question about the data: what the first and the second label of MB_YESNO return. }
  KeepData = IDYES;
  DeleteData = IDNO;

  { Of ServiceState, besides the values that Windows uses. }
  StateAbsent = 0;
  StateStopped = 1;
  StateStarting = 2;
  StateRunning = 4;
  StateUnknown = -1;

  SC_MANAGER_CONNECT = 1;
  SERVICE_QUERY_STATUS = 4;
  SERVICE_START = $10;
  ERROR_SERVICE_DOES_NOT_EXIST = 1060;

  WTS_CURRENT_SESSION = $FFFFFFFF;
  WTSUserName = 5;
  WTSDomainName = 7;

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

function WTSQuerySessionInformation(Server: NativeInt; Session: DWORD; InfoClass: Integer; var Buffer: NativeInt; var Bytes: DWORD): BOOL;
external 'WTSQuerySessionInformationW@{sys}\wtsapi32.dll stdcall setuponly';
procedure WTSFreeMemory(Memory: NativeInt);
external 'WTSFreeMemory@{sys}\wtsapi32.dll stdcall setuponly';

var
  { What PrepareToInstall found. }
  HadService, HadData, UseData: Boolean;
  ServiceTarget, AppTarget: String;

  Account: String;     { who may read the API token, from precheck }
  AppClosed: Boolean;  { also if only some could be closed }
  Failure: String;     { why the new version does not run; empty after a success }
  Unrestored: String;  { why the old version does not run either, if that is known }
  TokenMoved: Boolean; { the old version was installed again, for Account }
  State: String;       { what does not work now; empty if everything does }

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

{ A deleted service stays until every program has closed its handles to it. Without it
  the drives are not monitored, so with Ask the user gets the chance to help. }
function ServiceGone(const Ask: Boolean): Boolean;
var
  I: Integer;
begin
  repeat
    for I := 1 to 60 do begin
      Result := ServiceState(False) = StateAbsent;
      if Result then
        Exit;
      Sleep(500);
    end;
  until not Ask or WizardSilent or (SuppressibleMsgBox('Windows belum selesai menghapus service Optimus Sentinel yang lama, ' +
    'biasanya karena jendela Services atau Task Manager masih terbuka.' + #13#10#13#10 +
    'Tutup jendela itu, juga di sesi pengguna lain, lalu coba lagi. Sampai ini selesai, drive TIDAK dipantau.',
    mbError, MB_RETRYCANCEL, IDCANCEL) <> IDRETRY);
end;

function MarkedForDeletion: Boolean;
begin
  Result := RegValueExists(HKLM64, ServiceKey, 'DeleteFlag');
end;

{ Stopping takes up to 30 seconds and starting up to 60. }
procedure StartAgain;
var
  I, Now: Integer;
begin
  for I := 1 to 90 do begin
    Now := ServiceState(True);
    if (Now = StateRunning) or (Now = StateAbsent) or MarkedForDeletion then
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

{ Returns the value of a line of check-data. }
function Value(const Lines, Name: String): String;
var
  I: Integer;
begin
  Result := #13#10 + Lines + #13#10;
  I := Pos(#13#10 + Name + '=', Result);
  if I = 0 then
    Result := ''
  else begin
    Delete(Result, 1, I + Length(Name) + 2);
    Result := Copy(Result, 1, Pos(#13#10, Result) - 1);
  end;
end;

{ Returns why the running service works without its database, or nothing if it has it
  open. The service itself runs either way. Restored tells that it is of the version
  that was there before. }
function WithoutDatabase(const App: String; const Restored: Boolean): String;
var
  Exe, Params, Text, Kind: String;
begin
  { Only the new program knows the command for certain. }
  Exe := App + '\sentineld.exe';
  Params := 'check-data --wait';
  if Restored then begin
    if FileExists(App + '\sentineld.new.exe') then
      Exe := App + '\sentineld.new.exe';
    Params := 'check-data';
  end;
  Result := '';
  Kind := '';
  if Sentineld(Exe, Params, Text) then begin
    Kind := Value(Text, 'state');
    if (Value(Text, 'in-use') = 'yes') and (Restored or (Kind = 'ready')) then
      Exit;
  end;
  if Kind = '' then
    Result := Text
  else if Kind = 'missing' then
    Result := 'File database tidak ada.'
  else if Kind = 'newer' then
    Result := 'Database berasal dari versi Optimus Sentinel yang lebih baru. Pasang versi itu untuk memakai histori lagi.'
  else if Restored then begin { the new version can finish a migration that was cut short }
    Result := 'Versi sebelumnya tidak membuka database, biasanya karena susunannya sudah diubah oleh versi baru. ' +
      'Histori tidak hilang: atasi sebab kegagalan, lalu jalankan lagi installer versi {#AppVersion} ini, dan histori bisa dipakai lagi. ' +
      'Pembacaan sampai saat itu tidak tersimpan.';
    if Value(Text, 'backup') <> '' then
      Result := Result + #13#10 + 'Salinan database dari sebelum perubahan: ' + Value(Text, 'backup');
  end else if Kind = 'older' then
    Result := 'Susunan database belum diperbarui ke versi {#AppVersion}.'
  else
    Result := 'Service belum membuka database.';
  Result := Result + #13#10#13#10 + 'Service mencoba membuka database lagi pada setiap siklus dan mencatat sebabnya di ' +
    DataDir + '\sentineld.log.';
end;

{ Tells whether somebody is logged on to this desktop. That is who gets access to the
  API token, and sentineld could only find out after the files were copied. }
function SessionHasUser: Boolean;
var
  Buffer: NativeInt;
  Bytes: DWORD;
  I, InfoClass: Integer;
begin
  Result := True;
  for I := 1 to 2 do begin
    InfoClass := WTSUserName;
    if I = 2 then
      InfoClass := WTSDomainName;
    Buffer := 0;
    Bytes := 0;
    if WTSQuerySessionInformation(0, WTS_CURRENT_SESSION, InfoClass, Buffer, Bytes) then begin
      Result := Result and (Bytes > 2); { more than the end of the text }
      WTSFreeMemory(Buffer);
    end else
      Result := False;
  end;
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
  Result := State = '';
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
  if not SessionHasUser then begin
    Result := 'Tidak ada pengguna yang login di sesi desktop ini, jadi tidak ada yang bisa diberi izin membaca token API. ' +
      'Jalankan installer ini dari desktop pengguna yang akan memakai aplikasinya. Tidak ada yang diubah.';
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
    if MarkedForDeletion then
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
        'Folder itu berisi histori dan pengaturan, tetapi service Optimus Sentinel tidak terpasang.' + #13#10#13#10 +
        'Pilih Ya bila Optimus Sentinel pernah dipasang di komputer ini, juga bila pemasangan sebelumnya gagal atau terhenti. ' +
        'Pilih Tidak bila Anda tidak mengenali folder itu, karena program tidak bisa memastikan siapa yang membuatnya. ' +
        'Pemasangan lalu dibatalkan, dan tidak ada yang diubah.', mbConfirmation, MB_YESNO or MB_DEFBUTTON2, IDNO) = IDYES;
    if not UseData then
      Result := 'Pemasangan dibatalkan, dan tidak ada yang diubah. Service Optimus Sentinel tidak terpasang, jadi drive tidak dipantau.' + #13#10#13#10 +
        'Untuk mempertahankan histori dan pengaturan di ' + DataDir + ', jalankan lagi installer ini tanpa mode senyap dan pilih Ya.' + #13#10#13#10 +
        'Hanya bila data itu memang tidak diinginkan, pindahkan folder itu ke tempat lain sebelum menjalankan lagi installer ini.';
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

{ Gets a program out of the way that is not needed any more. It loses its name first,
  because a file that is in use can often be renamed but not deleted: an .old.exe must
  not outlive a success, see ReplaceService. }
function Discard(const Path, Kind: String): Boolean;
var
  I: Integer;
  Name: String;
begin
  Result := not FileExists(Path + Kind);
  if Result then
    Exit;
  for I := 1 to 9 do begin
    Name := Path + '.del' + IntToStr(I) + '.exe';
    if not FileExists(Name) or DeleteFile(Name) then begin
      Result := Rename(Path + Kind, Name);
      if Result then
        Remove(Name);
      Exit;
    end;
  end;
end;

{ Staged is false if the new file could be put in its place at once. An .old.exe that is
  still there is the version to go back to, and not the program that is replaced now. }
function SwapIn(const Path: String; const Staged: Boolean): Boolean;
begin
  if not Staged then
    Result := Remove(Path + '.new.exe') { left by an earlier attempt }
  else begin
    if FileExists(Path + '.old.exe') then
      Result := Discard(Path, '.exe')
    else
      Result := Rename(Path + '.exe', Path + '.old.exe');
    Result := Result and Rename(Path + '.new.exe', Path + '.exe');
  end;
end;

{ The new program stays as .new.exe: the uninstaller needs commands that an old one
  may not have. }
procedure SwapOut(const Path: String);
begin
  if FileExists(Path + '.old.exe') then begin
    if FileExists(Path + '.new.exe') then
      Discard(Path, '.exe')
    else if FileExists(Path + '.exe') then
      Rename(Path + '.exe', Path + '.new.exe');
    Rename(Path + '.old.exe', Path + '.exe');
  end;
end;

{ An .old.exe is there from the exchange until the new service runs. If there is one at
  the start, the attempt before was interrupted, and it is the last version known to
  work. The exception is a service that runs: it was created after the exchange, so the
  attempt did succeed and only the cleaning up is missing. }
function SettleEarlierAttempt(const App: String; var Interrupted: Boolean): Boolean;
var
  I: Integer;
begin
  Result := True;
  Interrupted := FileExists(App + '\sentineld.old.exe') or FileExists(App + '\sentinel.old.exe');
  if not Interrupted then
    Exit;
  for I := 1 to 60 do begin
    if ServiceState(False) <> StateStarting then
      Break;
    Sleep(1000);
  end;
  if ServiceState(False) = StateRunning then begin
    Interrupted := False;
    Result := Discard(App + '\sentineld', '.old.exe') and Discard(App + '\sentinel', '.old.exe');
  end;
end;

{ Returns why it failed. Changed tells whether Recover has something to undo. }
function ReplaceService(const App: String; var Changed: Boolean): String;
var
  NewExe, Text, Params: String;
  Interrupted: Boolean;
begin
  NewExe := App + '\' + ServiceTarget;
  if not Sentineld(NewExe, 'precheck', Account) then begin
    Result := Account;
    Account := '';
    Exit;
  end;
  if HadService and Sentineld(NewExe, 'check-data', Text) and (Value(Text, 'state') = 'newer') then begin
    Result := 'Database di ' + DataDir + ' berasal dari versi Optimus Sentinel yang lebih baru, dan versi {#AppVersion} tidak bisa membukanya.';
    Exit;
  end;
  if not SettleEarlierAttempt(App, Interrupted) then begin
    Result := 'File dari pemasangan sebelumnya masih dipakai: ' + App + '\*.old.exe';
    Exit;
  end;
  { Nothing is monitored then, so from here on Recover can only improve things. }
  Changed := Interrupted or not HadService;
  AppClosed := True;
  if not Sentineld(NewExe, 'close-app', Text) then begin
    Result := Text;
    Exit;
  end;
  AppClosed := Text <> 'Aplikasi yang ditutup: 0';

  Changed := True;
  if HadService then begin
    { The old program, or the new one if the old one was missing. }
    if not Sentineld(App + '\sentineld.exe', 'uninstall', Text) then begin
      Result := Text;
      Exit;
    end;
    if not ServiceGone(True) then begin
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
  HasOld: Boolean;
begin
  HasOld := FileExists(App + '\sentineld.old.exe');
  if HasOld and (ServiceState(False) <> StateAbsent) then
    Sentineld(App + '\sentineld.exe', 'uninstall', Text);
  SwapOut(App + '\sentineld');
  SwapOut(App + '\sentinel');
  if ServiceState(False) <> StateAbsent then
    StartAgain;
  { It can neither be started nor installed before it is gone. }
  if MarkedForDeletion and not ServiceGone(True) then
    Unrestored := 'Windows belum selesai menghapus service yang lama.'
  else if ServiceState(False) <> StateAbsent then begin
    if ServiceState(False) <> StateRunning then
      Unrestored := 'Service yang lama tidak mau berjalan lagi.';
  end else if HasOld or (ServiceTarget <> 'sentineld.exe') then begin
    TokenMoved := Sentineld(App + '\sentineld.exe', 'install --user "' + Account + '" --use-existing-data', Text);
    if not TokenMoved then
      Unrestored := Text;
  end;
end;

{ Tells the user what works after a failure, in State, and more about it in the result. }
function Explain(const App: String): String;
var
  Text: String;
begin
  Result := '';
  if ServiceState(False) = StateRunning then begin
    State := 'Versi {#AppVersion} tidak terpasang. Service dari versi sebelumnya berjalan, jadi drive tetap dipantau.';
    Text := WithoutDatabase(App, True);
    if Text = '' then
      State := State + ' Histori dan pengaturan tetap dipakai.'
    else begin
      State := State + #13#10#13#10 + '{#NoDatabase}';
      Result := Result + #13#10#13#10 + Text;
    end;
  end else begin
    State := 'PERHATIAN: drive TIDAK dipantau sekarang, karena service Optimus Sentinel tidak berjalan.' + #13#10#13#10 +
      'Atasi sebab kegagalan atau restart komputer, lalu jalankan lagi installer ini.';
    if DirExists(DataDir) then begin
      if ServiceState(False) = StateAbsent then
        State := State + ' Pilih Ya bila installer bertanya apakah data lama dipakai, supaya histori dan pengaturan tetap ada.';
      Result := Result + #13#10#13#10 + 'Folder data ' + DataDir + ' tidak dihapus.';
    end;
    if Unrestored <> '' then
      Result := Result + #13#10#13#10 + 'Service juga tidak bisa dikembalikan seperti semula: ' + Unrestored;
  end;
  if AppClosed then
    State := State + #13#10#13#10 + '{#AppWasClosed}';
  if TokenMoved then
    Result := Result + #13#10#13#10 + 'Service dipasang ulang untuk ' + Account + ', jadi izin membaca token API sekarang milik akun itu.';
end;

procedure CurStepChanged(CurStep: TSetupStep);
var
  App, Details: String;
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
    Discard(App + '\sentineld', '.old.exe');
    Discard(App + '\sentinel', '.old.exe');
    WizardForm.StatusLabel.Caption := 'Memeriksa database...';
    Details := WithoutDatabase(App, False);
    if Details <> '' then begin
      State := 'Versi {#AppVersion} terpasang dan drive dipantau.' + #13#10#13#10 + '{#NoDatabase}';
      SuppressibleMsgBox(State + #13#10#13#10 + Details, mbError, MB_OK, IDOK);
    end;
    Exit;
  end;

  if Changed then begin
    WizardForm.StatusLabel.Caption := 'Mengembalikan versi sebelumnya...';
    try
      Recover(App);
    except
      Unrestored := GetExceptionMessage;
    end;
  end;
  Details := Explain(App);
  SuppressibleMsgBox('Optimus Sentinel versi {#AppVersion} tidak bisa dipasang.' + #13#10#13#10 + Failure + #13#10#13#10 + State + Details,
    mbCriticalError, MB_OK, IDOK);
end;

procedure CurPageChanged(CurPageID: Integer);
begin
  if (CurPageID <> wpFinished) or (State = '') then
    Exit;
  WizardForm.FinishedHeadingLabel.Caption := 'Pemasangan gagal';
  if Failure = '' then
    WizardForm.FinishedHeadingLabel.Caption := 'Terpasang, tetapi tanpa database';
  WizardForm.FinishedLabel.Caption := State;
  WizardForm.FinishedLabel.AdjustHeight;
end;

function GetCustomSetupExitCode: Integer;
begin
  Result := 0;
  if Failure <> '' then
    Result := FailedExitCode
  else if State <> '' then
    Result := NoDatabaseExitCode;
end;

{ Setup looks at the mutex itself, but the uninstaller does not. }
function InitializeUninstall: Boolean;
begin
  Result := not CheckForMutexes(SetupRuns);
  if Result then
    CreateMutex(SetupRuns)
  else
    SuppressibleMsgBox('Installer atau penghapus Optimus Sentinel sedang berjalan. Tunggu sampai selesai, lalu coba lagi. Tidak ada yang diubah.',
      mbError, MB_OK, IDOK);
end;

procedure RefuseUninstall(const Reason: String);
var
  Now: String;
begin
  Now := 'Service Optimus Sentinel tidak berjalan, jadi drive TIDAK dipantau sekarang.';
  if ServiceState(False) = StateRunning then
    Now := 'Service Optimus Sentinel masih berjalan.';
  if AppClosed then
    Now := Now + #13#10#13#10 + '{#AppWasClosed}';
  SuppressibleMsgBox('Optimus Sentinel tidak dihapus.' + #13#10#13#10 + Reason + #13#10#13#10 + Now, mbCriticalError, MB_OK, IDOK);
  Abort;
end;

{ The first button is the default one for Enter: Inno Setup names none to Windows, which
  then takes the first (nDefaultButton of TASKDIALOGCONFIG). Esc and closing do nothing
  without a cancel button. A failed dialog returns 0 or raises an exception. The path is on
  the buttons, because Inno Setup makes the dialog as wide as a text that contains one. }
procedure AskAboutData(const Exe: String);
var
  Text: String;
  Answer: Integer;
begin
  { A service from another folder uses the same data. }
  if UninstallSilent or not DirExists(DataDir) or (ForeignProgram <> '') then
    Exit;
  Answer := KeepData;
  try
    Answer := SuppressibleTaskDialogMsgBox('Simpan histori dan pengaturan?',
      'Histori drive, alert, dan pengaturan masih ada di komputer ini. Bila dihapus, semuanya hilang dan tidak bisa dikembalikan.' + #13#10#13#10 +
      'Catatan notifikasi dan berkas jendela tiap pengguna di %LOCALAPPDATA%\OptimusSentinel tetap ada pada kedua pilihan.',
      mbConfirmation, MB_YESNO, ['Simpan histori dan pengaturan' + #10 + 'Folder ' + DataDir + ' dibiarkan dan bisa dipakai lagi oleh pemasangan berikutnya.',
      'Hapus permanen' + #10 + 'Folder ' + DataDir + ' dihapus beserta seluruh isinya. Ini tidak bisa dibatalkan.'], 0, KeepData);
  except
    Log('The question about the data failed, so it is kept: ' + GetExceptionMessage);
  end;
  if Answer <> DeleteData then
    Exit;
  if not ServiceGone(False) then
    SuppressibleMsgBox('Windows belum selesai menghapus service Optimus Sentinel, jadi folder data ' + DataDir + ' TIDAK dihapus.' + #13#10#13#10 +
      'Tutup jendela Services dan Task Manager, atau restart komputer, lalu hapus sendiri folder itu.', mbError, MB_OK, IDOK)
  else if not Sentineld(Exe, 'delete-data --yes', Text) then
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
  AppClosed := True;
  if not Sentineld(Exe, 'close-app', Text) then
    RefuseUninstall(Text);
  AppClosed := Text <> 'Aplikasi yang ditutup: 0';
  if Present and not Sentineld(Exe, 'uninstall', Text) then begin
    StartAgain;
    RefuseUninstall(Text);
  end;
  AskAboutData(Exe);
  Remove(App + '\sentineld.exe');
  Remove(App + '\sentineld.new.exe');
  Remove(App + '\sentinel.exe');
end;
