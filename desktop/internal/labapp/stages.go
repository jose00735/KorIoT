package labapp

import (
	"crypto/md5"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// setupStages are what "Set up everything" runs, in order.
var setupStages = []string{"host", "java", "sdk", "avd", "python", "root", "frida"}

func (e *Engine) recipe() []*Stage {
	return []*Stage{
		{ID: "host", Title: "Host check", Group: "setup",
			Summary: "Checks Windows, memory, disk space and the hypervisor the emulator needs.",
			run:     stageHost, check: func(e *Engine) bool { return e.flag("host") == "ok" }},
		{ID: "java", Title: "Java", Group: "setup",
			Summary: "Downloads a private Eclipse Temurin 17 JRE (needed by the Android SDK tools).",
			run:     stageJava, check: func(e *Engine) bool { return exists(e.paths.Java()) }},
		{ID: "sdk", Title: "Android SDK", Group: "setup",
			Summary: "Researches and downloads the SDK command-line tools, shows you Google's SDK terms, then installs adb, the emulator and the Android 11 image.",
			run:     stageSDK, check: sdkReady},
		{ID: "avd", Title: "Emulator", Group: "setup",
			Summary: "Creates the koriot-lab Android 11 virtual device and checks hardware acceleration.",
			run:     stageAVD, check: avdReady},
		{ID: "python", Title: "Python", Group: "setup",
			Summary: "Installs uv, a private Python, and mitmproxy, Frida and Bumble in a virtual environment.",
			run:     stagePython, check: pythonReady},
		{ID: "root", Title: "Boot & root", Group: "setup",
			Summary: "First boot: root, and the mitmproxy CA added to Android's trusted certificates (in memory, re-added at every boot).",
			run:     stageRoot, check: func(e *Engine) bool { return avdReady(e) && e.flag("rooted") == deviceID(e) }},
		{ID: "frida", Title: "Frida & VPN", Group: "setup",
			Summary: "Installs the matching frida-server and the WireGuard app with a tunnel to mitmproxy.",
			run:     stageFrida, check: func(e *Engine) bool { return e.flag("frida") != "" && e.flag("wireguard") != "" && avdReady(e) }},
		{ID: "app", Title: "Vendor app", Group: "device",
			Summary: "Copies the vendor app (VTA+, eWeLink, …) from your phone or from APK files into the emulator.",
			run:     stageApp, check: func(e *Engine) bool {
				return avdReady(e) && e.Settings().Package != "" && e.flag("app:"+e.Settings().Package) == deviceID(e)
			}},
		{ID: "phone", Title: "Phone", Group: "device", Optional: true,
			Summary: "Guides you through Developer options, USB debugging and the Bluetooth HCI snoop log on your real phone, checking each step. Needed for Bluetooth captures.",
			run:     stagePhone, check: func(e *Engine) bool { return e.flag("phone") != "" }},
		{ID: "jadx", Title: "Decompiler", Group: "device", Optional: true,
			Summary: "Downloads jadx so you can read the vendor app's code and find what to hook.",
			run:     stageJadx, check: func(e *Engine) bool { return jadxBin(e) != "" }},
		{ID: "capture", Title: "Capture", Group: "capture",
			Summary: "Records what the vendor app sends while you tag each action: Wi-Fi and cloud traffic from the emulator, Bluetooth from your phone's log, or both.",
			run:     func(c *Ctx) error { return errors.New("start captures from the Capture tab") }},
		{ID: "report", Title: "Report", Group: "capture",
			Summary: "Builds capture-report.md: redacted, grouped by action, with the differentials a plugin is written from.",
			run:     func(c *Ctx) error { return errors.New("build reports from the Report tab") }},
	}
}

// ---------- host ----------

func stageHost(c *Ctx) error {
	if runtime.GOOS != "windows" {
		c.Info("not Windows (%s/%s): skipping the Windows-specific checks", runtime.GOOS, runtime.GOARCH)
		if runtime.GOOS == "linux" && !exists("/dev/kvm") {
			c.Warn("/dev/kvm is missing: the emulator will be very slow without KVM")
		}
		c.e.setFlag("host", "ok")
		return nil
	}
	ps := `$ErrorActionPreference='SilentlyContinue';` +
		`$cs=Get-CimInstance Win32_ComputerSystem; $p=Get-CimInstance Win32_Processor | Select-Object -First 1;` +
		`$f=Get-CimInstance Win32_OptionalFeature -Filter "Name='HypervisorPlatform'";` +
		`$os=Get-CimInstance Win32_OperatingSystem; $d=Get-PSDrive -Name ($env:LOCALAPPDATA.Substring(0,1));` +
		`[pscustomobject]@{ram=[int64]$cs.TotalPhysicalMemory; hyper=[bool]$cs.HypervisorPresent;` +
		`vtfw=[bool]$p.VirtualizationFirmwareEnabled; whpx=[int]$f.InstallState; os=$os.Caption;` +
		`build=$os.BuildNumber; free=[int64]$d.Free; cpu=$p.Name; cores=[int]$p.NumberOfLogicalProcessors} | ConvertTo-Json -Compress`
	out, err := c.Exec(RunOpts{Timeout: time.Minute, Quiet: true}, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", ps)
	if err != nil {
		return fmt.Errorf("could not read system information: %w", err)
	}
	var h struct {
		RAM   int64  `json:"ram"`
		Hyper bool   `json:"hyper"`
		VTFW  bool   `json:"vtfw"`
		WHPX  int    `json:"whpx"`
		OS    string `json:"os"`
		Build string `json:"build"`
		Free  int64  `json:"free"`
		CPU   string `json:"cpu"`
		Cores int    `json:"cores"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &h); err != nil {
		return fmt.Errorf("unexpected system information: %s", out)
	}
	c.Info("%s (build %s)", h.OS, h.Build)
	c.Info("CPU: %s, %d threads · RAM: %s · free on lab drive: %s", strings.TrimSpace(h.CPU), h.Cores, human(h.RAM), human(h.Free))
	if h.RAM < 8<<30 {
		c.Warn("less than 8 GB of RAM: give the emulator 3 GB in Settings and close other apps while capturing")
	}
	if h.Free < 6<<30 {
		return fmt.Errorf("only %s free: the lab needs about 10 GB (SDK, Android image, tools)", human(h.Free))
	}
	if h.Free < 12<<30 {
		c.Warn("%s free: the lab uses about 10 GB", human(h.Free))
	}
	if !h.VTFW && !h.Hyper {
		c.Warn("CPU virtualization looks disabled in the BIOS/UEFI (Intel VT-x / AMD-V / SVM). The emulator needs it.")
	}
	if h.WHPX == 1 {
		c.OK("Windows Hypervisor Platform is enabled")
	} else {
		c.Warn("Windows Hypervisor Platform is not enabled; the emulator needs it for hardware acceleration")
		ans, err := c.Ask("choice", "Enable Windows Hypervisor Platform?",
			"The Android emulator uses the Windows Hypervisor Platform for speed. Enabling it needs administrator rights (Windows will show a UAC prompt) and a restart of Windows.\n\nIf you prefer, skip it and enable it later in “Turn Windows features on or off”.",
			"Enable now", "Skip")
		if err != nil {
			return err
		}
		if ans == "Enable now" {
			cmd := `Start-Process powershell -Verb RunAs -Wait -ArgumentList '-NoProfile','-Command','Enable-WindowsOptionalFeature -Online -FeatureName HypervisorPlatform -All -NoRestart'`
			if _, err := c.Exec(RunOpts{Timeout: 15 * time.Minute}, "powershell.exe", "-NoProfile", "-Command", cmd); err != nil {
				return fmt.Errorf("enabling the hypervisor failed or was cancelled: %w", err)
			}
			return errors.New("Windows Hypervisor Platform enabled: restart Windows, then press “Set up everything” again")
		}
		c.Warn("continuing without the hypervisor; the emulator may refuse to start")
	}
	c.e.setFlag("host", "ok")
	return nil
}

// ---------- java ----------

func stageJava(c *Ctx) error {
	a, err := c.researchJRE()
	if err != nil {
		return err
	}
	file, err := c.Download(a)
	if err != nil {
		return err
	}
	if strings.HasSuffix(file, ".zip") {
		if err := c.Unzip(file, c.e.paths.JRE(), true); err != nil {
			return err
		}
	} else {
		os.RemoveAll(c.e.paths.JRE())
		os.MkdirAll(c.e.paths.JRE(), 0o755)
		if _, err := c.Exec(RunOpts{}, "tar", "-xzf", file, "-C", c.e.paths.JRE(), "--strip-components=1"); err != nil {
			return err
		}
	}
	_, err = c.Exec(RunOpts{Timeout: time.Minute}, c.e.paths.Java(), "-version")
	return err
}

// ---------- sdk ----------

func sdkReady(e *Engine) bool {
	return exists(e.paths.ADB()) && exists(e.paths.Emulator()) && exists(e.paths.SDKManager()) &&
		exists(filepath.Join(e.paths.SDK, "system-images", "android-30", "google_apis", "x86_64", "system.img"))
}

var pctRe = regexp.MustCompile(`(\d{1,3})%`)

func stageSDK(c *Ctx) error {
	p := c.e.paths
	if !exists(p.Java()) {
		return errors.New("Java is missing: run the “Java” stage first")
	}
	if !exists(p.SDKManager()) {
		a, err := c.researchCmdlineTools()
		if err != nil {
			return err
		}
		file, err := c.Download(a)
		if err != nil {
			return err
		}
		if err := c.Unzip(file, filepath.Join(p.SDK, "cmdline-tools", "latest"), true); err != nil {
			return err
		}
	}
	lastLogged := -10
	keep := func(line string) bool {
		if strings.HasPrefix(line, "Picked up ") {
			return false
		}
		if m := pctRe.FindStringSubmatch(line); m != nil && strings.Contains(line, "[") {
			var n int
			fmt.Sscan(m[1], &n)
			c.Progress(float64(n)/100, strings.TrimSpace(line))
			if n-lastLogged >= 10 || n == 100 {
				lastLogged = n
				return true
			}
			return false
		}
		return true
	}
	if cli := androidCLI(p); cli != "" {
		// Command-line tools 23+ replaced sdkmanager with the Android CLI: it no longer
		// asks for each license, so the lab shows the terms itself before downloading.
		if c.e.flag("sdk_tos") == "" {
			ans, err := c.Ask("license", "Android SDK Terms of Service",
				"Google's Terms of Service and License Agreement for the Android Software Development Kit apply to the SDK, the emulator and the Android 11 system image the lab downloads:\n\n"+
					"https://developer.android.com/studio/terms\n\n"+
					"Read them, then Accept to continue. The lab runs the Android CLI with --no-metrics, so it does not send usage data to Google.",
				"Accept", "Decline")
			if err != nil {
				return err
			}
			if ans != "Accept" {
				return errors.New("the Android SDK terms were declined, so the SDK cannot be installed")
			}
			c.e.setFlag("sdk_tos", time.Now().Format(time.RFC3339))
		}
		c.Info("installing platform-tools (adb), the emulator and the Android 11 image (about 1.5 GB)…")
		if _, err := c.ExecFiltered(RunOpts{Timeout: 2 * time.Hour}, keep, cli, "--no-metrics", "--sdk="+p.SDK,
			"sdk", "install", "platform-tools", "emulator", strings.ReplaceAll(systemImage, ";", "/")); err != nil {
			return err
		}
	} else {
		if err := c.sdkLicenses(); err != nil {
			return err
		}
		c.Info("installing platform-tools (adb), the emulator and the Android 11 image (about 1.5 GB)…")
		if _, err := c.ExecFiltered(RunOpts{Timeout: 2 * time.Hour}, keep, p.SDKManager(), "--sdk_root="+p.SDK,
			"--install", "platform-tools", "emulator", systemImage); err != nil {
			return err
		}
	}
	if !sdkReady(c.e) {
		return errors.New("sdkmanager finished but some packages are missing; see the terminal")
	}
	return nil
}

// androidCLI returns the Android CLI launcher shipped with command-line tools 23+, or "".
func androidCLI(p Paths) string {
	bin := filepath.Join(p.SDK, "cmdline-tools", "latest", "bin")
	names := []string{"android"}
	if runtime.GOOS == "windows" {
		names = []string{"android.exe", "android.bat", "android.cmd"}
	}
	for _, n := range names {
		if f := filepath.Join(bin, n); exists(f) {
			return f
		}
	}
	return ""
}

// sdkLicenses runs `sdkmanager --licenses` and shows each license to you.
func (c *Ctx) sdkLicenses() error {
	p := c.e.paths
	cmd := command(c.ctx, p.SDKManager(), "--sdk_root="+p.SDK, "--licenses")
	cmd.Env = c.e.Env()
	hideWindow(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	var text []string
	declined := false
	emit := func(line string) {
		text = append(text, line)
		c.log("out", line)
	}
	w := &lineWriter{emit: emit}
	w.partial = func(tail string) bool {
		switch {
		case strings.Contains(tail, "Review licenses") && strings.Contains(tail, "(y/N)"):
			c.log("out", strings.TrimSpace(tail)+" y")
			fmt.Fprintln(stdin, "y")
			text = nil
			return true
		case strings.Contains(tail, "(y/N)"):
			body := strings.TrimSpace(strings.Join(text, "\n"))
			text = nil
			title := "Android SDK license"
			if m := regexp.MustCompile(`License ([\w-]+):`).FindStringSubmatch(body); m != nil {
				title = "License: " + m[1]
			}
			ans, err := c.Ask("license", title, body, "Accept", "Decline")
			if err != nil || ans != "Accept" {
				declined = true
				fmt.Fprintln(stdin, "n")
				return true
			}
			fmt.Fprintln(stdin, "y")
			return true
		}
		return false
	}
	cmd.Stdout, cmd.Stderr = w, w
	c.log("cmd", "> sdkmanager --licenses")
	if err := cmd.Run(); err != nil && !declined {
		w.Flush()
		return fmt.Errorf("sdkmanager --licenses: %w", err)
	}
	w.Flush()
	if declined {
		return errors.New("a license was declined; the SDK packages cannot be installed without it")
	}
	return nil
}

// ExecFiltered is Exec with a per-line filter deciding what reaches the log.
func (c *Ctx) ExecFiltered(opts RunOpts, keep func(line string) bool, name string, args ...string) (string, error) {
	cmd := command(c.ctx, name, args...)
	cmd.Env = append(c.e.Env(), opts.Env...)
	hideWindow(cmd)
	var all strings.Builder
	w := &lineWriter{emit: func(line string) {
		all.WriteString(line + "\n")
		if keep(line) {
			c.log("out", line)
		}
	}}
	cmd.Stdout, cmd.Stderr = w, w
	c.log("cmd", "> "+quoteArgs(name, args))
	err := cmd.Run()
	w.Flush()
	if err != nil {
		return all.String(), fmt.Errorf("%s failed: %w", filepath.Base(name), err)
	}
	return all.String(), nil
}

// ---------- avd ----------

// avdReady reports whether koriot-lab exists and uses the current system image.
func avdReady(e *Engine) bool {
	data, err := os.ReadFile(filepath.Join(e.paths.AVDHome, avdName+".avd", "config.ini"))
	if err != nil || !exists(avdIni(e)) || e.flag("avdgen") != avdGen || deviceID(e) == "" {
		return false
	}
	return strings.Contains(strings.ReplaceAll(string(data), "\\", "/"), "image.sysdir.1="+imageDir)
}

// avdGen changes when an older lab could have left the device unusable, so
// it is rebuilt once. Generation 2: lab 0.5.0-0.5.2 ran "adb disable-verity",
// which leaves an Android 11 device in a boot loop (vbmeta digest mismatch).
const avdGen = "2"

// deviceID identifies the current koriot-lab device; flags for things
// installed on it (root setup, vendor app) store it, so a rebuilt device
// starts clean.
func deviceID(e *Engine) string { return e.flag("avdid") }

func stageAVD(c *Ctx) error {
	p := c.e.paths
	if !sdkReady(c.e) {
		return errors.New("the Android SDK is not installed yet")
	}
	if avdReady(c.e) {
		// recreating would wipe the device: root, certificate, Frida and the vendor app
		c.OK("the koriot-lab device already exists; keeping it")
		return nil
	}
	if exists(avdIni(c.e)) {
		c.Warn("rebuilding the koriot-lab device once: earlier lab versions could leave it unable to boot (or on an image without ARM translation). Root, Frida and the vendor app are set up again afterwards.")
		c.e.killEmulator()
		c.Exec(RunOpts{Timeout: 2 * time.Minute}, p.AVDManager(), "delete", "avd", "-n", avdName)
		os.RemoveAll(filepath.Join(p.AVDHome, avdName+".avd"))
		os.Remove(avdIni(c.e))
	}
	// a new device starts empty: root, CA, frida-server, WireGuard and the vendor app must be redone
	for _, k := range []string{"rooted", "frida", "wireguard", "avdid", "avdgen"} {
		c.e.setFlag(k, "")
	}
	if _, err := c.Exec(RunOpts{Stdin: strings.NewReader("no\n"), Timeout: 5 * time.Minute}, p.AVDManager(),
		"create", "avd", "-n", avdName, "-k", systemImage, "-d", "pixel_6", "--force"); err != nil {
		return err
	}
	cfg := filepath.Join(p.AVDHome, avdName+".avd", "config.ini")
	data, err := os.ReadFile(cfg)
	if err != nil {
		return fmt.Errorf("AVD config not found at %s: %w", cfg, err)
	}
	set := map[string]string{
		"hw.ramSize": fmt.Sprint(c.e.Settings().RAMMB), "disk.dataPartition.size": "8G",
		"hw.keyboard": "yes", "hw.gpu.enabled": "yes", "hw.gpu.mode": "auto", "showDeviceFrame": "no",
		"hw.audioInput": "no", "hw.camera.back": "none", "hw.camera.front": "none",
	}
	var out []string
	for _, l := range strings.Split(strings.ReplaceAll(string(data), "\r", ""), "\n") {
		k := strings.TrimSpace(strings.SplitN(l, "=", 2)[0])
		if _, ok := set[k]; ok || l == "" {
			continue
		}
		out = append(out, l)
	}
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, k+"="+set[k])
	}
	if err := os.WriteFile(cfg, []byte(strings.Join(out, "\n")+"\n"), 0o644); err != nil {
		return err
	}
	c.e.setFlag("avdid", time.Now().Format("20060102-150405"))
	c.e.setFlag("avdgen", avdGen)
	c.OK("virtual device %s created (%d MB RAM, 8 GB data)", avdName, c.e.Settings().RAMMB)
	accel, _ := c.Exec(RunOpts{Timeout: time.Minute}, p.Emulator(), "-accel-check")
	if !strings.Contains(strings.ToLower(accel), "is installed and usable") && !strings.Contains(accel, "accel:\n0") {
		c.Warn("hardware acceleration may be unavailable (see the output above). On Windows enable “Windows Hypervisor Platform”.")
	}
	return nil
}

// ---------- python ----------

func requirementsHash(e *Engine) string {
	data, _ := os.ReadFile(e.script("requirements.txt"))
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:8])
}

func pythonReady(e *Engine) bool {
	return exists(e.paths.VenvPython()) && e.flag("python") == requirementsHash(e) &&
		exists(filepath.Join(e.paths.MitmConf(), "mitmproxy-ca-cert.pem"))
}

func stagePython(c *Ctx) error {
	p := c.e.paths
	if !exists(p.UV()) {
		a, err := c.researchGitHub("astral-sh/uv", uvAssetPattern())
		if err != nil {
			return err
		}
		file, err := c.Download(a)
		if err != nil {
			return err
		}
		dir := filepath.Dir(p.UV())
		if strings.HasSuffix(file, ".zip") {
			if err := c.Unzip(file, dir, true); err != nil {
				return err
			}
		} else {
			os.RemoveAll(dir)
			os.MkdirAll(dir, 0o755)
			if _, err := c.Exec(RunOpts{}, "tar", "-xzf", file, "-C", dir, "--strip-components=1"); err != nil {
				return err
			}
		}
		if !exists(p.UV()) {
			return fmt.Errorf("uv was not found after extracting %s", a.Name)
		}
	}
	uv := p.UV()
	if _, err := c.Exec(RunOpts{Timeout: 20 * time.Minute}, uv, "python", "install", "3.12"); err != nil {
		return err
	}
	if !exists(p.VenvPython()) {
		if _, err := c.Exec(RunOpts{Timeout: 10 * time.Minute}, uv, "venv", "--python", "3.12", p.Venv); err != nil {
			return err
		}
	}
	c.Progress(0.4, "installing mitmproxy, frida, bumble…")
	if _, err := c.Exec(RunOpts{Timeout: 30 * time.Minute}, uv, "pip", "install", "--python", p.VenvPython(),
		"-r", c.e.script("requirements.txt")); err != nil {
		return err
	}
	if err := c.ensureMitmCA(); err != nil {
		return err
	}
	c.e.setFlag("python", requirementsHash(c.e))
	return nil
}

// ensureMitmCA runs mitmdump once so it creates its CA certificate.
func (c *Ctx) ensureMitmCA() error {
	ca := filepath.Join(c.e.paths.MitmConf(), "mitmproxy-ca-cert.pem")
	if exists(ca) {
		c.OK("mitmproxy CA present: %s", ca)
		return nil
	}
	c.Info("starting mitmproxy once to create its certificate authority…")
	if _, err := c.e.StartProc("mitm-init", c.stage, nil, c.e.paths.VenvBin("mitmdump"), "--listen-port", "58080"); err != nil {
		return err
	}
	defer c.e.StopProc("mitm-init")
	for i := 0; i < 60; i++ {
		if exists(ca) {
			c.OK("mitmproxy CA created")
			return nil
		}
		if err := c.Sleep(time.Second); err != nil {
			return err
		}
	}
	return errors.New("mitmproxy did not create its CA; see the terminal")
}

// ---------- root ----------

// subjectHashOld is OpenSSL's -subject_hash_old, the file name Android uses for CA certificates.
func subjectHashOld(pemData []byte) (string, error) {
	block, _ := pem.Decode(pemData)
	if block == nil {
		return "", errors.New("not a PEM certificate")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return "", err
	}
	sum := md5.Sum(cert.RawSubject)
	return fmt.Sprintf("%08x", uint32(sum[0])|uint32(sum[1])<<8|uint32(sum[2])<<16|uint32(sum[3])<<24), nil
}

func (c *Ctx) bootRooted() (string, error) { return c.bootRootedWithin(15 * time.Minute) }

func (c *Ctx) bootRootedWithin(timeout time.Duration) (string, error) {
	if err := c.e.PowerOn(); err != nil {
		return "", err
	}
	serial, err := c.waitBoot(timeout)
	if err != nil {
		return "", err
	}
	if _, err := c.adb(serial, "root"); err != nil {
		return "", err
	}
	c.Sleep(3 * time.Second)
	if _, err := c.adb(serial, "wait-for-device"); err != nil {
		return "", err
	}
	return serial, nil
}

// bootRootedRetry boots the emulator rooted; if it hangs (black screen), it is
// closed and started once more.
func (c *Ctx) bootRootedRetry() (string, error) {
	for attempt := 1; ; attempt++ {
		serial, err := c.bootRootedWithin(6 * time.Minute)
		if err == nil || attempt == 2 || c.ctx.Err() != nil {
			return serial, err
		}
		c.Warn("the emulator did not finish starting (%v); closing it and trying once more", err)
		c.e.killEmulator()
	}
}

func stageRoot(c *Ctx) error {
	if _, err := os.ReadFile(filepath.Join(c.e.paths.MitmConf(), "mitmproxy-ca-cert.pem")); err != nil {
		return errors.New("the mitmproxy CA is missing: run the “Python” stage first")
	}
	serial, err := c.bootRootedRetry()
	if err != nil {
		return err
	}
	// The system partition is never modified: "adb disable-verity" leaves an
	// Android 11 emulator in a boot loop. The CA is added to the trusted
	// certificate folder in memory instead, and the lab re-adds it at every boot.
	hash, err := c.e.injectCA(serial)
	if err != nil {
		return err
	}
	c.OK("mitmproxy CA trusted by Android as system certificate %s.0 (re-added automatically at every boot)", hash)
	c.e.setFlag("rooted", deviceID(c.e))
	return nil
}

var caMu sync.Mutex

// injectCA adds the mitmproxy CA to /system/etc/security/cacerts by mounting
// a tmpfs copy of that folder over it (Android 7 to 13). It lasts until the
// emulator stops; apps started afterwards trust the CA.
func (e *Engine) injectCA(serial string) (string, error) {
	caMu.Lock() // the boot hook and a running stage may both ask
	defer caMu.Unlock()
	pemData, err := os.ReadFile(filepath.Join(e.paths.MitmConf(), "mitmproxy-ca-cert.pem"))
	if err != nil {
		return "", errors.New("the mitmproxy CA is missing: run the “Python” stage first")
	}
	hash, err := subjectHashOld(pemData)
	if err != nil {
		return "", err
	}
	const dir = "/system/etc/security/cacerts"
	dst := dir + "/" + hash + ".0"
	if out, _ := e.adbQuick(10*time.Second, serial, "shell", "ls", dst); strings.Contains(out, hash+".0") && !strings.Contains(out, "No such") {
		return hash, nil
	}
	e.Log("vm", "cmd", "> adb root; mount a tmpfs copy of "+dir+" with the mitmproxy CA added")
	e.adbQuick(10*time.Second, serial, "root")
	time.Sleep(2 * time.Second)
	e.adbQuick(30*time.Second, serial, "wait-for-device")
	tmp := filepath.Join(e.paths.Cache, hash+".0")
	if err := os.WriteFile(tmp, pemData, 0o644); err != nil {
		return "", err
	}
	if out, err := e.adbQuick(30*time.Second, serial, "push", tmp, "/data/local/tmp/koriot-ca.pem"); err != nil {
		return "", fmt.Errorf("could not copy the CA to the emulator: %v %s", err, out)
	}
	script := strings.Join([]string{
		"set -e",
		"rm -rf /data/local/tmp/koriot-cacerts",
		"mkdir -p -m 700 /data/local/tmp/koriot-cacerts",
		"cp " + dir + "/* /data/local/tmp/koriot-cacerts/",
		"mount -t tmpfs tmpfs " + dir,
		"cp /data/local/tmp/koriot-cacerts/* " + dir + "/",
		"cp /data/local/tmp/koriot-ca.pem " + dst,
		"chown root:root " + dir + "/*",
		"chmod 644 " + dir + "/*",
		"chcon u:object_r:system_file:s0 " + dir + "/*",
		"rm -rf /data/local/tmp/koriot-cacerts",
		"echo koriot-ca-ok",
	}, "; ")
	// adbd runs as root after "adb root", so the script needs no su
	out, err := e.adbQuick(60*time.Second, serial, "shell", "sh -c '"+script+"' 2>&1")
	if !strings.Contains(out, "koriot-ca-ok") {
		return "", fmt.Errorf("could not add the CA to Android's trusted certificates: %v %s", err, out)
	}
	if out, _ := e.adbQuick(10*time.Second, serial, "shell", "ls", dst); !strings.Contains(out, hash+".0") || strings.Contains(out, "No such") {
		return "", errors.New("the CA certificate is not in place after adding it")
	}
	e.Log("vm", "ok", "mitmproxy CA trusted ("+hash+".0)")
	return hash, nil
}

// ---------- frida & wireguard ----------

func (c *Ctx) fridaVersion() (string, error) {
	out, err := c.Exec(RunOpts{Quiet: true, Timeout: time.Minute}, c.e.paths.VenvPython(), "-c", "import frida;print(frida.__version__)")
	if err != nil {
		return "", errors.New("frida is not installed in the lab's Python: run “Python”")
	}
	l := lines(out)
	return l[len(l)-1], nil
}

func stageFrida(c *Ctx) error {
	p := c.e.paths
	serial, err := c.bootRooted()
	if err != nil {
		return err
	}
	ver, err := c.fridaVersion()
	if err != nil {
		return err
	}
	abi, _ := c.adb(serial, "shell", "getprop", "ro.product.cpu.abi")
	arch := map[string]string{"x86_64": "x86_64", "arm64-v8a": "arm64", "x86": "x86", "armeabi-v7a": "arm"}[strings.TrimSpace(abi)]
	if arch == "" {
		return fmt.Errorf("unsupported emulator ABI %q", abi)
	}
	name := fmt.Sprintf("frida-server-%s-android-%s", ver, arch)
	c.Info("frida %s in Python, so the emulator needs %s", ver, name)
	xz, err := c.Download(Asset{Name: name + ".xz",
		URL: fmt.Sprintf("https://github.com/frida/frida/releases/download/%s/%s.xz", ver, name)})
	if err != nil {
		return err
	}
	bin := filepath.Join(p.Cache, name)
	if _, err := c.Exec(RunOpts{Timeout: 2 * time.Minute}, p.VenvPython(), "-c",
		"import lzma,sys;open(sys.argv[2],'wb').write(lzma.open(sys.argv[1]).read())", xz, bin); err != nil {
		return err
	}
	if _, err := c.adb(serial, "push", bin, "/data/local/tmp/frida-server"); err != nil {
		return err
	}
	c.adb(serial, "shell", "chmod", "755", "/data/local/tmp/frida-server")
	c.e.setFlag("frida", ver)
	if err := c.e.startFridaServer(serial); err != nil {
		return err
	}

	apk, err := c.researchWireGuard()
	if err != nil {
		return err
	}
	file, err := c.Download(apk)
	if err != nil {
		return err
	}
	if _, err := c.adb(serial, "install", "-r", file); err != nil {
		return err
	}
	if err := c.pushWireGuardConfig(serial); err != nil {
		return err
	}
	c.e.setFlag("wireguard", apk.Name)
	_, err = c.Ask("info", "One-time step inside the emulator",
		"Import the tunnel into WireGuard (it is already copied into the emulator):\n\n"+
			"1. Open the WireGuard app in the emulator.\n"+
			"2. Tap + → Import from file or archive → Downloads → koriot.conf. The tunnel appears as “koriot”.\n"+
			"3. Leave it off for now. The lab tells you when to switch it on (only while a capture runs, because the tunnel goes to mitmproxy).",
		"Done")
	return err
}

func (e *Engine) startFridaServer(serial string) error {
	e.Log("vm", "cmd", "> adb shell /data/local/tmp/frida-server -D")
	e.adbQuick(5*time.Second, serial, "root")
	time.Sleep(time.Second)
	e.adbQuick(5*time.Second, serial, "shell", "pkill", "-f", "frida-server")
	// -D daemonizes; adb returns once the server is detached.
	if _, err := e.adbQuick(10*time.Second, serial, "shell", "/data/local/tmp/frida-server -D >/dev/null 2>&1 &"); err != nil {
		e.Log("vm", "warn", "frida-server start returned: "+err.Error())
	}
	time.Sleep(1500 * time.Millisecond)
	if out, _ := e.adbQuick(5*time.Second, serial, "shell", "pidof", "frida-server"); strings.TrimSpace(out) == "" {
		return errors.New("frida-server did not start")
	}
	e.Log("vm", "ok", "frida-server running")
	return nil
}

// ---------- vendor app ----------

func stageApp(c *Ctx) error {
	serial, err := c.bootRooted()
	if err != nil {
		return err
	}
	src, err := c.Ask("choice", "Where is the vendor app?",
		"The emulator has no Play Store, so the lab copies the app from your phone (USB debugging on, the same app installed and logged in or not) or from APK files you already have.",
		"From my phone (USB)", "From APK files")
	if err != nil {
		return err
	}
	var apks []string
	pkg := ""
	if src == "From my phone (USB)" {
		pkg, apks, err = c.pullFromPhone()
	} else {
		apks, err = c.uploadedAPKs()
	}
	if err != nil {
		return err
	}
	abis, _ := c.e.adbQuick(10*time.Second, serial, "shell", "getprop", "ro.product.cpu.abilist")
	c.Info("emulator ABIs: %s", abis)
	if needsARM(apks) && !strings.Contains(abis, "arm64-v8a") && !strings.Contains(abis, "armeabi") {
		return fmt.Errorf("this app only contains ARM code and this emulator image cannot translate ARM (ABIs: %s); run the “Emulator” stage again to switch to the Android 11 image", abis)
	}
	before, _ := c.e.adbQuick(15*time.Second, serial, "shell", "pm", "list", "packages", "-3")
	if len(apks) == 1 {
		_, err = c.adb(serial, "install", "-r", "-g", apks[0])
	} else {
		_, err = c.adb(serial, append([]string{"install-multiple", "-r", "-g"}, apks...)...)
	}
	if err != nil {
		return err
	}
	if pkg == "" {
		after, _ := c.e.adbQuick(15*time.Second, serial, "shell", "pm", "list", "packages", "-3")
		old := map[string]bool{}
		for _, l := range lines(before) {
			old[l] = true
		}
		for _, l := range lines(after) {
			if !old[l] {
				pkg = strings.TrimPrefix(l, "package:")
			}
		}
		if pkg == "" {
			ans, err := c.Ask("pick", "Which package did you install?", "It was already installed, so pick it from the list.",
				packagesFrom(after)...)
			if err != nil {
				return err
			}
			pkg = ans
		}
	}
	s := c.e.Settings()
	s.Package = pkg
	c.e.UpdateSettings(s)
	c.e.setFlag("app:"+pkg, deviceID(c.e))
	c.OK("%s installed in the emulator. Open it there and log in with your account.", pkg)
	return nil
}

// needsARM reports whether the APK set carries only ARM native-code splits.
func needsARM(apks []string) bool {
	arm, x86 := false, false
	for _, a := range apks {
		n := strings.ToLower(filepath.Base(a))
		arm = arm || strings.Contains(n, "arm64") || strings.Contains(n, "armeabi")
		x86 = x86 || strings.Contains(n, "x86")
	}
	return arm && !x86
}

func packagesFrom(out string) []string {
	var pk []string
	for _, l := range lines(out) {
		pk = append(pk, strings.TrimPrefix(l, "package:"))
	}
	sort.Strings(pk)
	return pk
}

func (c *Ctx) pullFromPhone() (string, []string, error) {
	vm := c.e.VM()
	if len(vm.Phones) == 0 {
		return "", nil, errors.New("no phone found: plug it in with USB debugging enabled and accept the “Allow USB debugging” prompt on the phone, then run this stage again")
	}
	phone := vm.Phones[0]
	if len(vm.Phones) > 1 {
		ans, err := c.Ask("pick", "Which phone?", "More than one device is connected.", vm.Phones...)
		if err != nil {
			return "", nil, err
		}
		phone = ans
	}
	out, err := c.e.adbQuick(20*time.Second, phone, "shell", "pm", "list", "packages", "-3")
	if err != nil {
		return "", nil, fmt.Errorf("cannot list apps on %s: %s", phone, out)
	}
	pkgs := packagesFrom(out)
	if def := c.e.Settings().Package; def != "" {
		pkgs = append([]string{def}, pkgs...)
	}
	pkg, err := c.Ask("pick", "Which app should be copied?", "Apps installed on "+phone+" (VTA+ is com.smart.vta).", pkgs...)
	if err != nil {
		return "", nil, err
	}
	paths, err := c.e.adbQuick(20*time.Second, phone, "shell", "pm", "path", pkg)
	if err != nil {
		return "", nil, fmt.Errorf("pm path %s: %s", pkg, paths)
	}
	dir := filepath.Join(c.e.paths.Cache, "apks", pkg)
	os.RemoveAll(dir)
	os.MkdirAll(dir, 0o755)
	var apks []string
	for _, l := range lines(paths) {
		remote := strings.TrimPrefix(l, "package:")
		local := filepath.Join(dir, filepath.Base(remote))
		if _, err := c.adb(phone, "pull", remote, local); err != nil {
			return "", nil, err
		}
		apks = append(apks, local)
	}
	s := c.e.Settings()
	s.PhoneSerial = phone
	c.e.UpdateSettings(s)
	c.OK("pulled %d APK file(s) of %s into %s", len(apks), pkg, dir)
	return pkg, apks, nil
}

// uploadedAPKs waits for the UI to upload APK files (it answers the prompt with their folder).
func (c *Ctx) uploadedAPKs() ([]string, error) {
	dir, err := c.Ask("upload", "Choose the APK files",
		"Select the app's APK, or all of its split APKs (base.apk + split_*.apk), then press Upload.", "Upload")
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var apks []string
	for _, en := range entries {
		if strings.HasSuffix(strings.ToLower(en.Name()), ".apk") {
			apks = append(apks, filepath.Join(dir, en.Name()))
		}
	}
	if len(apks) == 0 {
		return nil, errors.New("no .apk files were uploaded")
	}
	return apks, nil
}

// ---------- jadx ----------

func jadxBin(e *Engine) string {
	dir := filepath.Join(e.paths.Tools, "jadx")
	// the Windows bundle names the program with its version: jadx-gui-1.5.7.exe
	if m, _ := filepath.Glob(filepath.Join(dir, "jadx-gui*.exe")); len(m) > 0 {
		sort.Strings(m)
		return m[len(m)-1]
	}
	for _, cand := range []string{filepath.Join("bin", "jadx-gui.bat"), filepath.Join("bin", "jadx-gui")} {
		if p := filepath.Join(dir, cand); exists(p) {
			return p
		}
	}
	return ""
}

func stageJadx(c *Ctx) error {
	pattern := regexp.MustCompile(`^jadx-gui-[\d.]+-with-jre-win\.zip$`)
	if runtime.GOOS != "windows" {
		pattern = regexp.MustCompile(`^jadx-[\d.]+\.zip$`)
	}
	a, err := c.researchGitHub("skylot/jadx", pattern)
	if err != nil {
		return err
	}
	file, err := c.Download(a)
	if err != nil {
		return err
	}
	if err := c.Unzip(file, filepath.Join(c.e.paths.Tools, "jadx"), false); err != nil {
		return err
	}
	if jadxBin(c.e) == "" {
		return errors.New("jadx-gui not found after extracting")
	}
	c.OK("jadx ready. Use “Open in jadx” on the VM tab to read the vendor app.")
	return nil
}

// ---------- bluetooth ----------

func stageBluetooth(c *Ctx) error {
	p := c.e.paths
	c.Warn("note: the emulator's Bluetooth stack (netsim) comes with Android 13+ images, while the lab uses the Android 11 image because it can run ARM-only apps. If the vendor app does not see the dongle, capture Bluetooth on a real phone instead (HCI snoop log, lab/README.md option B).")
	if !exists(p.VenvBin("bumble-usb-probe")) {
		return errors.New("Bumble is not installed: run “Python” first")
	}
	if runtime.GOOS == "windows" {
		zadig := filepath.Join(p.Tools, "zadig.exe")
		if !exists(zadig) {
			a, err := c.researchGitHub("pbatard/libwdi", regexp.MustCompile(`^zadig-[\d.]+\.exe$`))
			if err != nil {
				return err
			}
			file, err := c.Download(a)
			if err != nil {
				return err
			}
			data, _ := os.ReadFile(file)
			if err := os.WriteFile(zadig, data, 0o755); err != nil {
				return err
			}
		}
		ans, err := c.Ask("choice", "Give the USB Bluetooth dongle to the lab",
			"Bumble drives the dongle directly, so it must use the WinUSB driver. Windows then stops using that dongle (keep your built-in Bluetooth for Windows).\n\n"+
				"In Zadig: Options → List All Devices → select the dongle → choose WinUSB → Replace Driver.\n\n"+
				"To undo later: Device Manager → the dongle → Uninstall device (tick “delete the driver”) → unplug and plug it again.",
			"Open Zadig", "Already on WinUSB")
		if err != nil {
			return err
		}
		if ans == "Open Zadig" {
			c.Exec(RunOpts{Timeout: 30 * time.Minute}, "powershell.exe", "-NoProfile", "-Command",
				"Start-Process -FilePath '"+zadig+"' -Wait")
		}
	}
	out, err := c.Exec(RunOpts{Timeout: time.Minute}, p.VenvBin("bumble-usb-probe"), "--verbose")
	if err != nil {
		return err
	}
	if !strings.Contains(strings.ToLower(out), "bluetooth") {
		return errors.New("Bumble did not find a Bluetooth controller it can open; check the dongle uses WinUSB")
	}
	s := c.e.Settings()
	s.Bluetooth = true
	c.e.UpdateSettings(s)
	c.e.setFlag("bt", "ok")
	c.OK("dongle usable. The emulator gets Bluetooth from the next power-on.")
	if c.e.VM().State != "off" {
		ans, _ := c.Ask("choice", "Restart the emulator now?", "Bluetooth is wired in when the emulator starts.", "Restart now", "Later")
		if ans == "Restart now" {
			c.e.PowerOff()
			c.Sleep(12 * time.Second)
			if _, err := c.bootRooted(); err != nil {
				return err
			}
		}
	}
	return nil
}

// SetupStages lists the stages "Set up everything" runs.
func SetupStages() []string { return append([]string(nil), setupStages...) }
