package main

// Windows autostart for `ginko serve`. See docs/specs/windows-autostart.md.
//
// The file name deliberately avoids the _windows suffix so the pure helpers
// and their tests build (and run in CI) on every OS.

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"time"
	"unicode/utf16"
)

const (
	winTaskName = "ginko-serve"
	serveAddr   = "127.0.0.1:8787"
)

// runCommand runs an external command and returns its combined output.
// Tests replace it so schtasks is never executed for real.
var runCommand = func(name string, args ...string) ([]byte, error) {
	return exec.Command(name, args...).CombinedOutput()
}

// portInUse reports whether something already accepts connections on addr.
var portInUse = func(addr string) bool {
	c, err := net.DialTimeout("tcp", addr, 500*time.Millisecond)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

func xmlEscape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// windowsTaskXML renders a Task Scheduler definition that starts
// `<bin> serve` at logon of userID, hidden, appending output to logPath.
func windowsTaskXML(bin, logPath, workDir, userID, systemRoot string) string {
	sys32 := systemRoot + `\System32`
	args := fmt.Sprintf(`--headless %s\cmd.exe /d /c ""%s" serve >> "%s" 2>&1"`, sys32, bin, logPath)
	u := xmlEscape(userID)
	return `<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>Starts ginko serve (http://` + serveAddr + `) at logon.</Description>
  </RegistrationInfo>
  <Triggers>
    <LogonTrigger>
      <Enabled>true</Enabled>
      <UserId>` + u + `</UserId>
    </LogonTrigger>
  </Triggers>
  <Principals>
    <Principal id="Author">
      <UserId>` + u + `</UserId>
      <LogonType>InteractiveToken</LogonType>
      <RunLevel>LeastPrivilege</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <Priority>5</Priority>
    <RestartOnFailure>
      <Interval>PT1M</Interval>
      <Count>3</Count>
    </RestartOnFailure>
    <Enabled>true</Enabled>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>` + xmlEscape(sys32+`\conhost.exe`) + `</Command>
      <Arguments>` + xmlEscape(args) + `</Arguments>
      <WorkingDirectory>` + xmlEscape(workDir) + `</WorkingDirectory>
    </Exec>
  </Actions>
</Task>
`
}

// encodeUTF16LE encodes s as UTF-16 little-endian with a BOM, the encoding
// schtasks /xml expects.
func encodeUTF16LE(s string) []byte {
	units := utf16.Encode([]rune(s))
	out := make([]byte, 2, 2+2*len(units))
	out[0], out[1] = 0xFF, 0xFE
	for _, u := range units {
		out = append(out, byte(u), byte(u>>8))
	}
	return out
}

// installWindowsTask registers (or replaces) the ginko-serve logon task and
// starts it now when nothing is listening on the serve port yet.
func installWindowsTask(bin, dataDir, userID, systemRoot string) error {
	logDir := filepath.Join(dataDir, "logs")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return err
	}
	logPath := filepath.Join(logDir, "ginko-serve.log")

	f, err := os.CreateTemp("", "ginko-serve-task-*.xml")
	if err != nil {
		return err
	}
	xmlPath := f.Name()
	defer os.Remove(xmlPath)
	_, werr := f.Write(encodeUTF16LE(windowsTaskXML(bin, logPath, dataDir, userID, systemRoot)))
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return werr
	}

	if out, err := runCommand("schtasks", "/create", "/tn", winTaskName, "/xml", xmlPath, "/f"); err != nil {
		return fmt.Errorf("schtasks /create failed: %v: %s", err, bytes.TrimSpace(out))
	}
	fmt.Printf("Scheduled task %q registered: ginko serve starts at logon (log: %s)\n", winTaskName, logPath)

	if portInUse(serveAddr) {
		fmt.Printf("Something is already listening on %s; left it running. The task takes over at next logon.\n", serveAddr)
		return nil
	}
	if out, err := runCommand("schtasks", "/run", "/tn", winTaskName); err != nil {
		fmt.Printf("Task registered but could not start it now (%v: %s). It will start at next logon, or run: schtasks /run /tn %s\n", err, bytes.TrimSpace(out), winTaskName)
		return nil
	}
	fmt.Printf("ginko serve started — listening on http://%s\n", serveAddr)
	return nil
}

// removeWindowsTask deletes the ginko-serve task. Missing task is not an error.
func removeWindowsTask() error {
	if _, err := runCommand("schtasks", "/query", "/tn", winTaskName); err != nil {
		fmt.Printf("No %q scheduled task found; nothing to remove.\n", winTaskName)
		return nil
	}
	if out, err := runCommand("schtasks", "/delete", "/tn", winTaskName, "/f"); err != nil {
		return fmt.Errorf("schtasks /delete failed: %v: %s", err, bytes.TrimSpace(out))
	}
	fmt.Printf("Scheduled task %q removed. A server that is already running keeps running until logoff.\n", winTaskName)
	return nil
}
