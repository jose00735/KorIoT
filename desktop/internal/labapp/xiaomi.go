package labapp

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Xiaomi, Redmi and POCO phones (MIUI / HyperOS) record the full Bluetooth
// log but leave it out of the standard bug report. Xiaomi's own log collector
// (the dialer code *#*#284#*#*) does include it, under
// /sdcard/MIUI/debug_log/<bugreport-…>/common/com.android.bluetooth/. The lab
// triggers that collector at stop, waits for the package, pulls only the
// Bluetooth log, and offers to delete the package from the phone.

const xiaomiLogDir = "/sdcard/MIUI/debug_log"

// isXiaomi tells Xiaomi-family phones apart by maker and OS properties.
func (e *Engine) isXiaomi(serial, maker string) bool {
	m := strings.ToLower(maker)
	if strings.Contains(m, "xiaomi") || strings.Contains(m, "redmi") || strings.Contains(m, "poco") {
		return true
	}
	for _, prop := range []string{"ro.mi.os.version.name", "ro.miui.ui.version.name"} {
		if v, _ := e.adbQuick(5*time.Second, serial, "shell", "getprop", prop); strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

// snoopFromDumpsys reads the mode the Bluetooth stack actually started with
// (newer Android builds, Xiaomi included, have no btsnooplogmode property).
var snoopDumpsys = regexp.MustCompile(`(?i)SnoopLogSettingAtEnable\s*=\s*(\w+)`)

func (e *Engine) snoopFromDumpsys(serial string) string {
	out, _ := e.adbQuick(10*time.Second, serial, "shell", "dumpsys", "bluetooth_manager")
	m := snoopDumpsys.FindStringSubmatch(out)
	if m == nil {
		return ""
	}
	switch strings.ToLower(m[1]) {
	case "full":
		return "full"
	case "filtered", "snoopheadersfiltered", "mediapktsfiltered":
		return "filtered"
	case "disabled":
		return "disabled"
	}
	return ""
}

// XiaomiTips is what the lab tells you before and during a capture on a Xiaomi phone.
const XiaomiTips = "Xiaomi phone: the lab collects the Bluetooth log with Xiaomi's own log tool when you stop.\n" +
	"• Don't restart the phone and don't turn Bluetooth off during the capture: both erase the log.\n" +
	"• Keep the phone unlocked on the home screen when you stop: the lab opens the dialer and types *#*#284#*#* for you.\n" +
	"• Xiaomi keeps only the last several minutes, so stop soon after the last action."

type remoteFile struct {
	path string
	size int64
}

// xiaomiFind lists btsnoop logs and log packages written after the marker file.
func (e *Engine) xiaomiFind(serial, marker string) []remoteFile {
	out, _ := e.adbQuick(20*time.Second, serial, "shell",
		fmt.Sprintf("find %s -newer %s -type f \\( -name 'btsnoop_hci.log*' -o -name '*.zip' \\) -exec stat -c '%%s %%n' {} + 2>/dev/null", xiaomiLogDir, marker))
	var files []remoteFile
	for _, line := range strings.Split(out, "\n") {
		parts := strings.SplitN(strings.TrimSpace(line), " ", 2)
		if len(parts) != 2 {
			continue
		}
		n, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil {
			continue
		}
		files = append(files, remoteFile{path: parts[1], size: n})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].path < files[j].path })
	return files
}

// xiaomiTrigger starts Xiaomi's log collector: first by broadcast (silent),
// then by opening the dialer and typing the code.
func (c *Ctx) xiaomiTrigger(serial, marker string) bool {
	e := c.e
	wait := func(d time.Duration) bool {
		end := time.Now().Add(d)
		for time.Now().Before(end) {
			if c.Sleep(2*time.Second) != nil {
				return false
			}
			out, _ := e.adbQuick(10*time.Second, serial, "shell", fmt.Sprintf("find %s -newer %s 2>/dev/null | head -1", xiaomiLogDir, marker))
			if strings.TrimSpace(out) != "" {
				return true
			}
		}
		return false
	}
	for _, action := range []string{"android.provider.Telephony.SECRET_CODE", "android.telephony.action.SECRET_CODE"} {
		e.adbQuick(10*time.Second, serial, "shell", "am", "broadcast", "-a", action, "-d", "android_secret_code://284")
	}
	if wait(8 * time.Second) {
		c.OK("Xiaomi's log tool started")
		return true
	}
	c.Info("opening the phone's dialer and typing *#*#284#*#* …")
	e.adbQuick(5*time.Second, serial, "shell", "input", "keyevent", "KEYCODE_WAKEUP")
	e.adbQuick(10*time.Second, serial, "shell", "am", "start", "-a", "android.intent.action.DIAL")
	c.Sleep(2 * time.Second)
	e.adbQuick(10*time.Second, serial, "shell", "input", "text", "'*#*#284#*#*'")
	if wait(12 * time.Second) {
		c.OK("Xiaomi's log tool started")
		e.adbQuick(5*time.Second, serial, "shell", "input", "keyevent", "KEYCODE_HOME")
		return true
	}
	return false
}

// pullXiaomiLog collects the Bluetooth log through Xiaomi's log tool.
func (c *Ctx) pullXiaomiLog(dir, serial string) ([]string, error) {
	e := c.e
	marker := "/sdcard/Download/.koriot-btlog-mark"
	if _, err := e.adbQuick(10*time.Second, serial, "shell", "touch", marker); err != nil {
		return nil, fmt.Errorf("can't write to the phone's storage: %w", err)
	}
	defer e.adbQuick(5*time.Second, serial, "shell", "rm", "-f", marker)
	c.Info("Xiaomi phone: collecting the Bluetooth log with Xiaomi's own log tool (*#*#284#*#*)")
	if !c.xiaomiTrigger(serial, marker) {
		ans, err := c.Ask("guide", "Dial *#*#284#*#* on the phone",
			"The lab couldn't start Xiaomi's log tool by itself (the phone may be locked).\n\n"+
				"1. Unlock the phone.\n2. Open the Phone app and type *#*#284#*#* (no call button needed).\n"+
				"3. Wait for the notification that the log is being collected, then press Continue.",
			"Continue", "Cancel")
		if err != nil || ans == "Cancel" {
			return nil, fmt.Errorf("Xiaomi's log tool wasn't started")
		}
	}
	// wait for the package: files appear, then stop growing
	c.Info("waiting for Xiaomi's log package (1 to 3 minutes)…")
	var last []remoteFile
	stable := 0
	deadline := time.Now().Add(5 * time.Minute)
	for time.Now().Before(deadline) {
		if err := c.Sleep(5 * time.Second); err != nil {
			return nil, err
		}
		files := e.xiaomiFind(serial, marker)
		c.Progress(1-float64(time.Until(deadline))/float64(5*time.Minute), fmt.Sprintf("Xiaomi log package: %d file(s)", len(files)))
		hasLog := false
		for _, f := range files {
			if strings.Contains(f.path, "btsnoop_hci.log") && f.size > 16 {
				hasLog = true
			}
		}
		same := len(files) == len(last)
		for i := 0; same && i < len(files); i++ {
			same = files[i] == last[i]
		}
		if same && len(files) > 0 {
			stable++
		} else {
			stable = 0
		}
		last = files
		if stable >= 2 && (hasLog || len(files) > 0) {
			break
		}
	}
	if len(last) == 0 {
		return nil, fmt.Errorf("Xiaomi's log tool didn't write a package in %s within 5 minutes", xiaomiLogDir)
	}
	// pull the Bluetooth logs; zip packages are opened locally and only their Bluetooth log is kept
	var logs []string
	n := 0
	for _, f := range last {
		local := filepath.Join(dir, fmt.Sprintf("phone-btsnoop-x%d.log", n))
		if strings.HasSuffix(f.path, ".zip") {
			local = filepath.Join(dir, fmt.Sprintf("xiaomi-package-%d.zip", n))
		}
		if _, err := e.adbQuick(3*time.Minute, serial, "pull", f.path, local); err != nil {
			continue
		}
		n++
		if strings.HasSuffix(local, ".zip") {
			got, _, _ := extractSnoopLogs(local, dir)
			os.Remove(local) // the package holds far more personal data than the lab needs
			for _, g := range got {
				renamed := filepath.Join(dir, fmt.Sprintf("phone-btsnoop-x%d.log", n))
				os.Rename(g, renamed)
				logs = append(logs, renamed)
				n++
			}
			continue
		}
		logs = append(logs, local)
		c.OK("pulled %s (%s)", f.path, human(f.size))
	}
	if len(logs) == 0 {
		return nil, fmt.Errorf("Xiaomi's log package has no Bluetooth log: check that “Bluetooth HCI snoop log” is Enabled and that the phone wasn't restarted during the capture")
	}
	// the same log is often written twice (debug_log/common and the bugreport folder): keep one of each size
	logs = dedupeBySize(logs)
	ans, _ := c.Ask("guide", "Delete Xiaomi's log package from the phone?",
		"Xiaomi's log tool saved a full diagnostic package on the phone ("+xiaomiLogDir+"). It holds much more than Bluetooth "+
			"(system logs, app activity). The lab already copied the Bluetooth log it needs.",
		"Delete it from the phone", "Keep it")
	if ans == "Delete it from the phone" {
		// only what this collection wrote: its bugreport-… folder, or the files themselves
		dirs := map[string]bool{}
		for _, f := range last {
			rel := strings.TrimPrefix(f.path, xiaomiLogDir+"/")
			top := strings.SplitN(rel, "/", 2)[0]
			if strings.HasPrefix(top, "bugreport") && top != rel {
				dirs[xiaomiLogDir+"/"+top] = true
			} else {
				dirs[f.path] = true
			}
		}
		for d := range dirs {
			e.adbQuick(30*time.Second, serial, "shell", "rm", "-rf", "'"+d+"'")
		}
		c.OK("deleted Xiaomi's log package from the phone")
	}
	return logs, nil
}

func dedupeBySize(paths []string) []string {
	seen := map[int64]bool{}
	var out []string
	for _, p := range paths {
		st, err := os.Stat(p)
		if err != nil {
			continue
		}
		if seen[st.Size()] {
			os.Remove(p)
			continue
		}
		seen[st.Size()] = true
		out = append(out, p)
	}
	return out
}
