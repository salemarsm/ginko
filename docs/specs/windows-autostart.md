# Spec: `ginko serve` autostart on Windows

Status: implemented on `feat/windows-autostart`.

## Problem

`installAutostart` (`cmd/ginko/setup_autostart.go`) covers systemd (Linux) and
launchd (macOS). On Windows it prints "not supported", so `ginko serve`
(`127.0.0.1:8787`) is down after every logoff or reboot until someone starts it
by hand.

## Mechanism

A **per-user Task Scheduler task** named `ginko-serve`, triggered **at logon of
the current user**. The task is registered with
`schtasks /create /tn ginko-serve /xml <file> /f`, not `/sc onlogon`.

Why the XML form:

| Option | Needs admin | Hidden window | Notes |
|---|---|---|---|
| `schtasks /create /sc onlogon` | **yes** ("Access denied" unelevated) | no | rejected |
| XML task, `LogonType=S4U` | **yes** | yes | rejected |
| XML task, `LogonTrigger` scoped to own user, `LogonType=InteractiveToken` | no | via `conhost --headless` | **chosen** |
| VBS/shortcut in the Startup folder | no | VBS only | VBScript is being phased out of Windows; no restart or "already running" policy |

(The admin results were checked on Windows 11 26200 from an unelevated shell.)

Task definition:

- Trigger: `LogonTrigger` with `UserId` = the current user (`DOMAIN\user`).
- Principal: the same user, `InteractiveToken`, `LeastPrivilege`.
- Action: `%SystemRoot%\System32\conhost.exe --headless
  %SystemRoot%\System32\cmd.exe /d /c ""<ginko.exe>" serve >> "<log>" 2>&1"`,
  with the working directory set to `~/.ginko`. `conhost --headless` keeps the
  console window hidden, even when Windows Terminal is the default terminal.
  `cmd` is there only to redirect output to the log.
- Settings: `ExecutionTimeLimit=PT0S` (the default would kill the server after
  72 h), `MultipleInstancesPolicy=IgnoreNew`, no battery stop conditions,
  `RestartOnFailure` 3× every 1 min, normal priority (5).

## Install

- `ginko setup autostart` (new, non-interactive) or answering "y" to the existing
  prompt in `ginko setup …`. Both call `installAutostart()`.
- On Windows, steps: write the XML (UTF-16 LE with BOM) to a temp file, run
  `schtasks /create … /xml … /f`, delete the temp file. If nothing is listening
  on `127.0.0.1:8787`, also run `schtasks /run /tn ginko-serve` so the server
  starts now rather than at the next logon. If the port is already in use, leave
  the running server alone and say so.
- The binary path comes from `os.Executable()`. `ginko serve` launches the
  sibling `memserver.exe`, so both must stay in that directory.

## Remove

- `ginko setup autostart --remove`. On Windows it checks with
  `schtasks /query /tn ginko-serve`; if the task exists it runs
  `schtasks /delete /tn ginko-serve /f`. If the task is missing, it prints that
  there is nothing to remove and exits 0.
- Removing the task does not stop a server that is already running. That server
  ends at logoff, or the user can stop it in Task Manager.
- On Linux and macOS, `--remove` prints the manual commands, because no
  uninstall existed before this change and that stays out of scope.

## Idempotency

- Install uses `/f`, so a second install replaces the task in place (for example
  after the binary moves). There is never more than one `ginko-serve` task.
- Remove with no task present succeeds.
- `IgnoreNew` keeps a second trigger from starting a second instance of the
  task.

## Log

`~/.ginko/logs/ginko-serve.log` (`%USERPROFILE%\.ginko\logs`). Output is
appended, and the directory is created at install.

## Tests (unit, no real `schtasks`)

- The XML contains the logon trigger and principal for the given user, the
  `conhost --headless` action with quoted bin and log paths, `PT0S`, and
  `IgnoreNew`, and XML-escapes special characters (`&`, `<`) in paths.
- The UTF-16 encoder writes a BOM followed by little-endian code units.
- Install runs `schtasks /create /tn ginko-serve /xml <tmp> /f`, creates the
  log dir, and deletes the temp file. It runs `/run` only when the port is free.
- Install surfaces a `schtasks /create` failure as an error.
- Remove runs `/delete` when the task exists, and is a no-op success when
  `/query` fails.

The command runner and the port probe are package variables, so tests swap
them for fakes.

## Live verification (manual)

Install with the built binary, confirm with `schtasks /query /tn ginko-serve /v`,
stop any manually started server only after the task is registered, run
`schtasks /run /tn ginko-serve`, and check that `http://127.0.0.1:8787/`
returns 200.
