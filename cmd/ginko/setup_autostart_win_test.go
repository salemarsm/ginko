package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeCall struct {
	name string
	args []string
}

// stubRunner replaces runCommand for the duration of a test and records calls.
// fail maps a schtasks verb ("/create", "/query", ...) to the error it returns.
func stubRunner(t *testing.T, fail map[string]error, onCall func(fakeCall)) *[]fakeCall {
	t.Helper()
	calls := &[]fakeCall{}
	orig := runCommand
	runCommand = func(name string, args ...string) ([]byte, error) {
		c := fakeCall{name: name, args: append([]string(nil), args...)}
		*calls = append(*calls, c)
		if onCall != nil {
			onCall(c)
		}
		if len(args) > 0 {
			if err, ok := fail[args[0]]; ok {
				return []byte("fake failure"), err
			}
		}
		return nil, nil
	}
	t.Cleanup(func() { runCommand = orig })
	return calls
}

func stubPort(t *testing.T, inUse bool) {
	t.Helper()
	orig := portInUse
	portInUse = func(string) bool { return inUse }
	t.Cleanup(func() { portInUse = orig })
}

func TestWindowsTaskXML(t *testing.T) {
	xml := windowsTaskXML(`C:\Tools\ginko.exe`, `C:\Users\me\.ginko\logs\ginko-serve.log`, `C:\Users\me\.ginko`, `PC\me`, `C:\Windows`)

	for _, want := range []string{
		`encoding="UTF-16"`,
		`<LogonTrigger>`,
		`<UserId>PC\me</UserId>`,
		`<LogonType>InteractiveToken</LogonType>`,
		`<RunLevel>LeastPrivilege</RunLevel>`,
		`<MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>`,
		`<ExecutionTimeLimit>PT0S</ExecutionTimeLimit>`,
		`<DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>`,
		`<StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>`,
		`<Command>C:\Windows\System32\conhost.exe</Command>`,
		`<Arguments>--headless C:\Windows\System32\cmd.exe /d /c &#34;&#34;C:\Tools\ginko.exe&#34; serve &gt;&gt; &#34;C:\Users\me\.ginko\logs\ginko-serve.log&#34; 2&gt;&amp;1&#34;</Arguments>`,
		`<WorkingDirectory>C:\Users\me\.ginko</WorkingDirectory>`,
	} {
		if !strings.Contains(xml, want) {
			t.Errorf("task XML missing %q\n---\n%s", want, xml)
		}
	}
	if strings.Count(xml, "<UserId>PC\\me</UserId>") != 2 {
		t.Errorf("want UserId in both trigger and principal\n%s", xml)
	}
}

func TestWindowsTaskXMLEscapesPaths(t *testing.T) {
	xml := windowsTaskXML(`C:\R&D <x>\ginko.exe`, `C:\l.log`, `C:\w&`, `PC\a&b`, `C:\Windows`)
	if strings.Contains(xml, `R&D`) || strings.Contains(xml, `<x>`) || strings.Contains(xml, `w&<`) || strings.Contains(xml, `a&b`) {
		t.Fatalf("unescaped XML special characters:\n%s", xml)
	}
	if !strings.Contains(xml, `R&amp;D &lt;x&gt;`) {
		t.Fatalf("expected escaped bin path:\n%s", xml)
	}
}

func TestEncodeUTF16LE(t *testing.T) {
	got := encodeUTF16LE("Aé")
	want := []byte{0xFF, 0xFE, 'A', 0x00, 0xE9, 0x00}
	if string(got) != string(want) {
		t.Fatalf("got % x, want % x", got, want)
	}
}

func TestInstallWindowsTask_CreatesAndStarts(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), ".ginko")
	stubPort(t, false)
	var xmlPath string
	calls := stubRunner(t, nil, func(c fakeCall) {
		if len(c.args) > 0 && c.args[0] == "/create" {
			xmlPath = c.args[4]
			b, err := os.ReadFile(xmlPath)
			if err != nil {
				t.Errorf("xml temp file not readable during /create: %v", err)
				return
			}
			if len(b) < 2 || b[0] != 0xFF || b[1] != 0xFE {
				t.Errorf("xml temp file is not UTF-16 LE with BOM")
			}
		}
	})

	if err := installWindowsTask(`C:\Tools\ginko.exe`, dataDir, `PC\me`, `C:\Windows`); err != nil {
		t.Fatal(err)
	}

	if len(*calls) != 2 {
		t.Fatalf("want 2 schtasks calls (create, run), got %#v", *calls)
	}
	create := (*calls)[0]
	if create.name != "schtasks" || strings.Join(create.args[:3], " ") != "/create /tn ginko-serve" || create.args[3] != "/xml" || create.args[5] != "/f" {
		t.Fatalf("unexpected create call: %#v", create)
	}
	run := (*calls)[1]
	if strings.Join(run.args, " ") != "/run /tn ginko-serve" {
		t.Fatalf("unexpected run call: %#v", run)
	}
	if _, err := os.Stat(xmlPath); !os.IsNotExist(err) {
		t.Fatalf("xml temp file not removed: %v", err)
	}
	if fi, err := os.Stat(filepath.Join(dataDir, "logs")); err != nil || !fi.IsDir() {
		t.Fatalf("log dir not created: %v", err)
	}
}

func TestInstallWindowsTask_PortBusySkipsRun(t *testing.T) {
	stubPort(t, true)
	calls := stubRunner(t, nil, nil)
	if err := installWindowsTask(`C:\g.exe`, t.TempDir(), `PC\me`, `C:\Windows`); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 1 || (*calls)[0].args[0] != "/create" {
		t.Fatalf("want only /create when port busy, got %#v", *calls)
	}
}

func TestInstallWindowsTask_CreateFailure(t *testing.T) {
	stubPort(t, false)
	calls := stubRunner(t, map[string]error{"/create": errors.New("exit status 1")}, nil)
	err := installWindowsTask(`C:\g.exe`, t.TempDir(), `PC\me`, `C:\Windows`)
	if err == nil {
		t.Fatal("want error when schtasks /create fails")
	}
	if len(*calls) != 1 {
		t.Fatalf("must not /run after failed create, got %#v", *calls)
	}
}

func TestRemoveWindowsTask_Exists(t *testing.T) {
	calls := stubRunner(t, nil, nil)
	if err := removeWindowsTask(); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 2 || strings.Join((*calls)[1].args, " ") != "/delete /tn ginko-serve /f" {
		t.Fatalf("unexpected calls: %#v", *calls)
	}
}

func TestRemoveWindowsTask_MissingIsNoop(t *testing.T) {
	calls := stubRunner(t, map[string]error{"/query": errors.New("exit status 1")}, nil)
	if err := removeWindowsTask(); err != nil {
		t.Fatalf("remove with no task must succeed, got %v", err)
	}
	if len(*calls) != 1 {
		t.Fatalf("must not /delete a missing task, got %#v", *calls)
	}
}

func TestRemoveWindowsTask_DeleteFailure(t *testing.T) {
	stubRunner(t, map[string]error{"/delete": errors.New("exit status 1")}, nil)
	if err := removeWindowsTask(); err == nil {
		t.Fatal("want error when /delete fails")
	}
}
