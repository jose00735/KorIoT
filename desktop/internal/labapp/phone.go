package labapp

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The real phone is the lab's Bluetooth radio: Android records every Bluetooth
// packet it sends and receives (the "HCI snoop log", no root needed) and the lab
// pulls that log through a bug report when a capture stops.

// PhoneInfo is what the UI shows about the connected phone.
type PhoneInfo struct {
	Serial    string `json:"serial"`
	Model     string `json:"model"`
	Maker     string `json:"maker"`
	Android   string `json:"android"`
	Snoop     string `json:"snoop"` // full, filtered, disabled, unknown
	Connected bool   `json:"connected"`
	Pending   bool   `json:"pending"` // waiting for "Allow USB debugging?"
	SetUp     bool   `json:"set_up"`  // the Phone stage finished for this phone
	Ready     bool   `json:"ready"`   // connected and the snoop log records full packets
	Xiaomi    bool   `json:"xiaomi"`  // MIUI/HyperOS: the log comes from Xiaomi's own log tool
	Tips      string `json:"tips,omitempty"`
}

func (e *Engine) phoneSerial() (serial string, pending bool) {
	vm := e.VM()
	want := e.Settings().PhoneSerial
	for _, p := range vm.Phones {
		if p == want {
			return p, false
		}
	}
	if len(vm.Phones) > 0 {
		return vm.Phones[0], false
	}
	return "", len(vm.Pending) > 0
}

// snoopMode reads the HCI snoop log setting without root.
func (e *Engine) snoopMode(serial string) string {
	mode, _ := e.adbQuick(5*time.Second, serial, "shell", "getprop", "persist.bluetooth.btsnooplogmode")
	switch strings.TrimSpace(mode) {
	case "full":
		return "full"
	case "filtered", "snoopheadersfiltered", "mediapktsfiltered":
		return "filtered"
	case "disabled":
		return "disabled"
	}
	// newer builds (Xiaomi HyperOS, Android 15+) have no property: ask the Bluetooth stack
	if m := e.snoopFromDumpsys(serial); m != "" {
		return m
	}
	// older Android versions use a secure setting instead
	v, _ := e.adbQuick(5*time.Second, serial, "shell", "settings", "get", "secure", "bluetooth_hci_log")
	switch strings.TrimSpace(v) {
	case "1":
		return "full"
	case "0":
		return "disabled"
	}
	return "unknown"
}

// Phone describes the connected phone (or that none is connected).
func (e *Engine) Phone() PhoneInfo {
	serial, pending := e.phoneSerial()
	if serial == "" {
		return PhoneInfo{Pending: pending, SetUp: e.flag("phone") != ""}
	}
	get := func(prop string) string {
		v, _ := e.adbQuick(5*time.Second, serial, "shell", "getprop", prop)
		return strings.TrimSpace(v)
	}
	p := PhoneInfo{Serial: serial, Connected: true, Model: get("ro.product.model"), Maker: get("ro.product.manufacturer"),
		Android: get("ro.build.version.release"), Snoop: e.snoopMode(serial)}
	p.SetUp = e.flag("phone") != ""
	p.Ready = p.Snoop == "full" || p.Snoop == "unknown"
	if p.Xiaomi = e.isXiaomi(serial, p.Maker); p.Xiaomi {
		p.Tips = XiaomiTips
	}
	return p
}

func makerPaths(maker string) (buildNumber, devOptions string) {
	switch m := strings.ToLower(maker); {
	case strings.Contains(m, "samsung"):
		return "Settings › About phone › Software information › Build number", "Settings › Developer options (at the very bottom)"
	case strings.Contains(m, "xiaomi"), strings.Contains(m, "redmi"), strings.Contains(m, "poco"):
		return "Settings › About phone › OS/MIUI version", "Settings › Additional settings › Developer options"
	case maker != "":
		return "Settings › About phone › Build number", "Settings › System › Developer options"
	}
	return "", ""
}

// stagePhone walks you through preparing the phone, checking each step over adb.
func stagePhone(c *Ctx) error {
	cancel := func(ans string, err error) error {
		if err != nil {
			return err
		}
		if ans == "Cancel" {
			return errors.New("phone setup cancelled")
		}
		return nil
	}

	ans, err := c.Ask("guide", "Step 1 of 4 · Turn on Developer options",
		"Your phone records its Bluetooth traffic only when Developer options are on. On the phone:\n\n"+
			"1. Open the build number screen and tap Build number 7 times, until it says “You are now a developer”:\n"+
			"   • Samsung: Settings › About phone › Software information › Build number\n"+
			"   • Xiaomi / Redmi / POCO: Settings › About phone › OS (or MIUI) version\n"+
			"   • Motorola, Pixel and most others: Settings › About phone › Build number\n"+
			"2. Enter your screen lock PIN if it asks.\n\n"+
			"Already a developer? Just continue.",
		"Next", "Cancel")
	if err := cancel(ans, err); err != nil {
		return err
	}

	ans, err = c.Ask("guide", "Step 2 of 4 · Turn on USB debugging and connect the phone",
		"1. Open Developer options:\n"+
			"   • Samsung: Settings › Developer options (at the very bottom)\n"+
			"   • Xiaomi / Redmi / POCO: Settings › Additional settings › Developer options\n"+
			"   • Others: Settings › System › Developer options\n"+
			"2. Turn on USB debugging.\n"+
			"3. Connect the phone to this PC with a data USB cable.\n"+
			"4. On the phone, accept “Allow USB debugging?” and tick “Always allow from this computer”.",
		"Check Connection", "Cancel")
	if err := cancel(ans, err); err != nil {
		return err
	}
	var serial string
	for attempt := 0; ; attempt++ {
		c.e.pollVM()
		vm := c.e.VM()
		if len(vm.Phones) == 1 {
			serial = vm.Phones[0]
			break
		}
		if len(vm.Phones) > 1 {
			serial, err = c.Ask("pick", "Which phone?", "More than one phone is connected. Choose the one you use for the vendor apps.", vm.Phones...)
			if err != nil {
				return err
			}
			break
		}
		var title, body string
		if len(vm.Pending) > 0 {
			title = "Accept the prompt on your phone"
			body = "The phone is connected but has not allowed this PC yet.\n\nUnlock the phone and tap Allow on “Allow USB debugging?” (tick “Always allow from this computer”).\n\nNo prompt? Unplug and plug the cable again, or in Developer options tap “Revoke USB debugging authorizations” and reconnect."
		} else {
			title = "No phone found yet"
			body = "Check that:\n• USB debugging is on (Developer options)\n• the cable carries data (some cables only charge)\n• the phone's USB mode is “File transfer” (pull down the notification shade, tap the USB notification)\n• the phone is unlocked"
		}
		ans, err := c.Ask("guide", title, body, "Check Again", "Cancel")
		if err := cancel(ans, err); err != nil {
			return err
		}
	}
	s := c.e.Settings()
	s.PhoneSerial = serial
	c.e.UpdateSettings(s)
	info := c.e.Phone()
	c.OK("connected: %s %s (Android %s, adb serial %s)", info.Maker, info.Model, info.Android, serial)

	_, devOpts := makerPaths(info.Maker)
	for info.Snoop != "full" {
		hint := "Find “Enable Bluetooth HCI snoop log”. If it offers choices, pick “Enabled” (not “Enabled Filtered”: filtered logs drop the packet contents the report needs)."
		title := "Step 3 of 4 · Turn on the Bluetooth HCI snoop log"
		switch info.Snoop {
		case "filtered":
			title = "Choose “Enabled”, not “Filtered”"
			hint = "The snoop log is on but filtered, which removes the packet contents. Change it to “Enabled”."
		case "unknown":
			title = "Step 3 of 4 · Turn on the Bluetooth HCI snoop log"
			hint += "\n\nThis phone does not report the setting over USB, so the lab cannot check it for you: press Done once it is on."
		}
		ans, err := c.Ask("guide", title, fmt.Sprintf("On your %s %s:\n\n1. Open %s.\n2. %s", info.Maker, info.Model, devOpts, hint), map[bool]string{true: "Done", false: "Check"}[info.Snoop == "unknown"], "Cancel")
		if err := cancel(ans, err); err != nil {
			return err
		}
		if info.Snoop == "unknown" {
			break
		}
		info.Snoop = c.e.snoopMode(serial)
	}
	c.OK("Bluetooth HCI snoop log: %s", info.Snoop)
	if info.Xiaomi {
		if _, err := c.Ask("guide", "Xiaomi phones: how the Bluetooth log is collected",
			"Your "+info.Maker+" "+info.Model+" records the Bluetooth log but leaves it out of normal bug reports. "+
				"When a capture stops, the lab collects it with Xiaomi's own log tool instead:\n\n"+XiaomiTips+
				"\n\nIf the phone is locked when you stop, the lab asks you to dial *#*#284#*#* yourself.", "Got It"); err != nil {
			return err
		}
	}

	c.Info("restarting Bluetooth on the phone so the log starts recording…")
	restarted := false
	for _, pair := range [][2][]string{
		{{"shell", "cmd", "bluetooth_manager", "disable"}, {"shell", "cmd", "bluetooth_manager", "enable"}},
		{{"shell", "svc", "bluetooth", "disable"}, {"shell", "svc", "bluetooth", "enable"}},
	} {
		if out, err := c.e.adbQuick(10*time.Second, serial, pair[0]...); err != nil || strings.Contains(strings.ToLower(out), "unknown") || strings.Contains(out, "Error") {
			continue
		}
		c.Sleep(3 * time.Second)
		if _, err := c.e.adbQuick(10*time.Second, serial, pair[1]...); err == nil {
			restarted = true
			break
		}
	}
	if restarted {
		c.OK("Bluetooth restarted")
	} else {
		ans, err := c.Ask("guide", "Step 4 of 4 · Turn Bluetooth off and on",
			"This phone does not let the lab restart Bluetooth over USB.\n\nOn the phone, turn Bluetooth off, wait 3 seconds, and turn it on again. Logging starts from then on.",
			"Done", "Cancel")
		if err := cancel(ans, err); err != nil {
			return err
		}
	}
	c.e.setFlag("phone", serial)
	c.OK("phone ready for Bluetooth captures. Keep it connected while you capture; the log is pulled when you stop.")
	return nil
}

// phoneClockOffset returns host time minus phone time, in seconds.
func (e *Engine) phoneClockOffset(serial string) (float64, error) {
	before := float64(time.Now().UnixNano()) / 1e9
	out, err := e.adbQuick(5*time.Second, serial, "shell", "date", "+%s.%N")
	after := float64(time.Now().UnixNano()) / 1e9
	if err != nil {
		return 0, err
	}
	out = strings.TrimSpace(out)
	if strings.Contains(out, "N") { // date without %N support
		out = strings.SplitN(out, ".", 2)[0]
	}
	phone, err := strconv.ParseFloat(out, 64)
	if err != nil {
		return 0, fmt.Errorf("phone clock: %q", out)
	}
	return (before+after)/2 - phone, nil
}

// phoneUTCOffset returns the phone's time zone offset from UTC in seconds
// (from `date +%z`, e.g. -0500 → -18000).
func (e *Engine) phoneUTCOffset(serial string) (float64, error) {
	out, err := e.adbQuick(5*time.Second, serial, "shell", "date", "+%z")
	if err != nil {
		return 0, err
	}
	return parseUTCOffset(strings.TrimSpace(out))
}

func parseUTCOffset(z string) (float64, error) {
	if len(z) != 5 || (z[0] != '+' && z[0] != '-') {
		return 0, fmt.Errorf("phone time zone: %q", z)
	}
	h, err1 := strconv.Atoi(z[1:3])
	m, err2 := strconv.Atoi(z[3:5])
	if err1 != nil || err2 != nil {
		return 0, fmt.Errorf("phone time zone: %q", z)
	}
	s := float64(h*3600 + m*60)
	if z[0] == '-' {
		s = -s
	}
	return s, nil
}

var pctBracket = regexp.MustCompile(`\[\s*(\d{1,3})%\]`)

// pullPhoneLog fetches the HCI snoop log from the phone into the session and parses it.
func (c *Ctx) pullPhoneLog(dir, serial string, offset float64) (int, error) {
	e := c.e
	var logs []string
	// 1. direct pull works on rooted phones and a few builds
	for i, remote := range []string{"/data/misc/bluetooth/logs/btsnoop_hci.log", "/data/log/bt/btsnoop_hci.log", "/sdcard/btsnoop_hci.log"} {
		local := filepath.Join(dir, fmt.Sprintf("phone-btsnoop-%d.log", i))
		if _, err := e.adbQuick(60*time.Second, serial, "pull", remote, local); err == nil {
			if st, err := os.Stat(local); err == nil && st.Size() > 16 {
				logs = append(logs, local)
				c.OK("pulled %s directly (%s)", remote, human(st.Size()))
				break
			}
		}
		os.Remove(local)
	}
	// 2. Xiaomi: the bug report never has it; Xiaomi's own log tool does
	if len(logs) == 0 && e.isXiaomi(serial, "") {
		got, err := c.pullXiaomiLog(dir, serial)
		if err != nil {
			return 0, err
		}
		logs = got
	}
	// 3. otherwise through a bug report (no root needed)
	if len(logs) == 0 {
		c.Info("asking the phone for a bug report; it contains the Bluetooth log. This takes 1 to 3 minutes: keep the phone connected and unlocked.")
		zipPath := filepath.Join(dir, "phone-bugreport.zip")
		lastLogged := -10
		_, err := c.ExecFiltered(RunOpts{Timeout: 12 * time.Minute}, func(line string) bool {
			if m := pctBracket.FindStringSubmatch(line); m != nil {
				n, _ := strconv.Atoi(m[1])
				c.Progress(float64(n)/100, "phone bug report "+m[1]+"%")
				if n-lastLogged >= 20 {
					lastLogged = n
					return true
				}
				return false
			}
			return true
		}, e.paths.ADB(), "-s", serial, "bugreport", zipPath)
		if err != nil {
			return 0, fmt.Errorf("bug report failed: %w", err)
		}
		var seen []string
		logs, seen, err = extractSnoopLogs(zipPath, dir)
		// the bug report holds far more personal data than the lab needs: keep only the Bluetooth log
		os.Remove(zipPath)
		if err != nil {
			return 0, err
		}
		if len(logs) == 0 {
			if len(seen) == 0 {
				c.Warn("the bug report has no Bluetooth files at all: this phone's maker leaves them out of bug reports")
			} else {
				c.Warn("Bluetooth-related files in the bug report (none is a btsnoop log):")
				for i, n := range seen {
					if i == 40 {
						c.Warn("  … and %d more", len(seen)-40)
						break
					}
					c.Warn("  %s", n)
				}
			}
			return 0, errors.New("the bug report has no Bluetooth log. The terminal lists the Bluetooth files it did contain. Check that “Bluetooth HCI snoop log” is Enabled, turn Bluetooth off and on, repeat the actions, and stop again")
		}
		c.OK("Bluetooth log found in the bug report (%d file(s)); the rest of the bug report was deleted", len(logs))
	}
	args := append([]string{e.script("ble/btsnoop.py")}, logs...)
	args = append(args, "--session", dir, "--clock-offset", fmt.Sprintf("%.3f", offset))
	out, err := c.Exec(RunOpts{Timeout: 5 * time.Minute}, e.paths.VenvPython(), args...)
	if err != nil {
		return 0, err
	}
	n := 0
	if m := regexp.MustCompile(`(\d+) events`).FindStringSubmatch(out); m != nil {
		n, _ = strconv.Atoi(m[1])
	}
	return n, nil
}

// btPath matches bug report entries that may hold Bluetooth logs. Makers name
// them differently: btsnoop_hci.log (AOSP), hci_snoop*.cfa (Qualcomm),
// BT_HCI_*.cfa under connsys/debuglogger (MediaTek), FS/data/log/bt (Samsung).
var btPath = regexp.MustCompile(`(?i)snoop|hci|bluetooth|/bt/|connsys|debuglogger`)

// extractSnoopLogs copies every btsnoop log in a bug report zip into dir. A file
// counts when its content starts with the btsnoop magic, whatever its name.
// seen lists the Bluetooth-looking entries, for diagnosis when none is a log.
func extractSnoopLogs(zipPath, dir string) (out []string, seen []string, err error) {
	z, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, nil, fmt.Errorf("open bug report: %w", err)
	}
	defer z.Close()
	type cand struct {
		f    *zip.File
		size uint64
	}
	var found []cand
	for _, f := range z.File {
		if f.FileInfo().IsDir() || !btPath.MatchString(f.Name) {
			continue
		}
		seen = append(seen, fmt.Sprintf("%s (%s)", f.Name, human(int64(f.UncompressedSize64))))
		if f.UncompressedSize64 <= 16 {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			continue
		}
		head := make([]byte, 8)
		_, err = io.ReadFull(rc, head)
		rc.Close()
		if err == nil && string(head) == "btsnoop\x00" {
			found = append(found, cand{f, f.UncompressedSize64})
		}
	}
	sort.Slice(found, func(i, j int) bool { return found[i].size > found[j].size })
	for i, cd := range found {
		if i == 4 {
			break
		}
		rc, err := cd.f.Open()
		if err != nil {
			return out, seen, err
		}
		local := filepath.Join(dir, fmt.Sprintf("phone-btsnoop-%d.log", i))
		w, err := os.Create(local)
		if err != nil {
			rc.Close()
			return out, seen, err
		}
		_, err = io.Copy(w, rc)
		rc.Close()
		w.Close()
		if err != nil {
			return out, seen, err
		}
		out = append(out, local)
	}
	return out, seen, nil
}
