package homeapp

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/jose00735/koriot/core/hub"
	"github.com/jose00735/koriot/desktop/internal/labapp"
)

// korhub binaries for the Pi, built by build/build.sh before the desktop.
//
//go:embed bin
var bins embed.FS

// HubPort is korhub's API port on the Pi.
const HubPort = 8737

func korhubBinary(arch string) ([]byte, error) {
	data, err := fs.ReadFile(bins, "bin/korhub-linux-"+arch)
	if err != nil {
		return nil, fmt.Errorf("this KorIoT build has no hub program for linux/%s (it is added by the release build)", arch)
	}
	return data, nil
}

// HasKorhub reports whether the Pi programs are bundled.
func HasKorhub() bool {
	_, err := fs.Stat(bins, "bin/korhub-linux-arm64")
	return err == nil
}

func (m *Manager) sshDir() string  { return filepath.Join(m.dir, "ssh") }
func (m *Manager) keyPath() string { return filepath.Join(m.sshDir(), "koriot_ed25519") }

// PublicKey returns the PC's SSH public key, if it exists.
func (m *Manager) PublicKey() string {
	b, err := os.ReadFile(m.keyPath() + ".pub")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// sshTool finds Windows' built-in OpenSSH client (or ssh on PATH elsewhere).
func sshTool(name string) (string, error) {
	if runtime.GOOS == "windows" {
		p := filepath.Join(os.Getenv("SystemRoot"), "System32", "OpenSSH", name+".exe")
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	return "", fmt.Errorf("%s was not found. On Windows, add it in Settings › Apps › Optional features › “OpenSSH Client”, then try again", name)
}

func (m *Manager) piTarget() (host, user string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.st.PiHost, m.st.PiUser
}

func (m *Manager) sshArgs(extra ...string) []string {
	return append([]string{"-i", m.keyPath(), "-o", "BatchMode=yes", "-o", "ConnectTimeout=10",
		"-o", "StrictHostKeyChecking=accept-new", "-o", "UserKnownHostsFile=" + filepath.Join(m.sshDir(), "known_hosts")}, extra...)
}

// ssh runs a command on the Pi.
func (m *Manager) ssh(c *labapp.Ctx, timeout time.Duration, quiet bool, command string) (string, error) {
	ssh, err := sshTool("ssh")
	if err != nil {
		return "", err
	}
	host, user := m.piTarget()
	return c.Exec(labapp.RunOpts{Timeout: timeout, Quiet: quiet}, ssh, m.sshArgs(user+"@"+host, command)...)
}

func (m *Manager) markPi(step, detail string) {
	m.mu.Lock()
	m.st.PiDone[step] = detail
	m.save()
	m.mu.Unlock()
}

func (m *Manager) piDone(step string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.st.PiDone[step] != ""
}

// PiStages are the guided steps that put the hub on a Raspberry Pi.
func (m *Manager) PiStages() []*labapp.Stage {
	return []*labapp.Stage{
		labapp.NewStage("pi-card", "Prepare the Pi", "Creates this PC's SSH key and guides you through writing the Raspberry Pi's SD card with Raspberry Pi Imager (name, Wi-Fi and this key).", "hub", false,
			m.stageCard, func(*labapp.Engine) bool { return m.PublicKey() != "" && m.piDone("card") }),
		labapp.NewStage("pi-connect", "Connect", "Finds the Pi on your network and signs in with the key.", "hub", false,
			m.stageConnect, func(*labapp.Engine) bool { return m.piDone("connect") }),
		labapp.NewStage("pi-install", "Install the hub", "Copies the KorIoT hub to the Pi and sets it to start at every boot.", "hub", false,
			m.stageInstall, func(*labapp.Engine) bool { return m.piInstalled() == hub.Version }),
		labapp.NewStage("pi-pair", "Pair & sync", "Pairs this PC with the Pi's hub, sends it your home, and makes it the hub that controls the devices.", "hub", false,
			m.stagePair, func(*labapp.Engine) bool { return m.piDone("pair") }),
	}
}

func (m *Manager) piInstalled() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.st.PiDone["install"]
}

func (m *Manager) stageCard(c *labapp.Ctx) error {
	keygen, err := sshTool("ssh-keygen")
	if err != nil {
		return err
	}
	if _, err := sshTool("ssh"); err != nil {
		return err
	}
	if m.PublicKey() == "" {
		os.MkdirAll(m.sshDir(), 0o700)
		if _, err := c.Exec(labapp.RunOpts{Timeout: time.Minute}, keygen, "-q", "-t", "ed25519", "-N", "", "-C", "koriot-pc", "-f", m.keyPath()); err != nil {
			return fmt.Errorf("could not create the SSH key: %w", err)
		}
		c.OK("created this PC's SSH key")
	}
	host, user := m.piTarget()
	name := strings.TrimSuffix(host, ".local")
	body := fmt.Sprintf(`1. Install Raspberry Pi Imager on this PC (https://www.raspberrypi.com/software/) and put the Pi's microSD card in the PC.
2. Choose your Raspberry Pi model (Pi Zero 2 W), then “Raspberry Pi OS Lite (64-bit)”, then the card.
3. When it asks about OS customisation, choose “Edit settings” and set:
   • Hostname: %s
   • Username: %s (any password)
   • Wireless LAN: your home Wi-Fi name and password, and your country (CO)
   • Services: enable SSH › “Allow public-key authentication only”, and paste this key:

%s

4. Write the card, put it in the Pi and power it. The first start takes 3 to 5 minutes.

The key lets this PC sign in to the Pi without a password; it never leaves this PC.`, name, user, m.PublicKey())
	ans, err := c.Ask("guide", "Write the Raspberry Pi's SD card", body, "The Pi is powered on", "Cancel")
	if err != nil {
		return err
	}
	if ans != "The Pi is powered on" {
		return errors.New("cancelled")
	}
	m.markPi("card", "yes")
	return nil
}

func (m *Manager) stageConnect(c *labapp.Ctx) error {
	host, user := m.piTarget()
	if host == "" || user == "" {
		return errors.New("enter the Pi's name (or IP address) and user in the Hubs tab first")
	}
	if m.PublicKey() == "" {
		return errors.New("run “Prepare the Pi” first: this PC has no SSH key yet")
	}
	c.Info("looking for %s on the network…", host)
	deadline := time.Now().Add(6 * time.Minute)
	for {
		addrs, err := net.DefaultResolver.LookupHost(context.Background(), host)
		if err == nil && len(addrs) > 0 {
			conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, "22"), 3*time.Second)
			if err == nil {
				conn.Close()
				c.OK("%s is up (%s)", host, strings.Join(addrs, ", "))
				break
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s did not appear on the network. Check the Pi has power and its light blinks, that the Wi-Fi name and password on the card are right, and that this PC is on the same network. If “.local” names don't work here, type the Pi's IP address from your router's device list", host)
		}
		c.Progress(0.3, "waiting for the Pi to finish its first start…")
		if err := c.Sleep(10 * time.Second); err != nil {
			return err
		}
	}
	out, err := m.ssh(c, time.Minute, false, "uname -m; . /etc/os-release; echo \"$PRETTY_NAME\"")
	if err != nil {
		if strings.Contains(out, "Permission denied") {
			return fmt.Errorf("the Pi refused the key. Rewrite the card with “Allow public-key authentication only” and this PC's key, user %q", user)
		}
		return fmt.Errorf("could not sign in to %s: %w", host, err)
	}
	arch := ""
	switch {
	case strings.Contains(out, "aarch64"):
		arch = "arm64"
	case strings.Contains(out, "armv6"), strings.Contains(out, "armv7"):
		arch = "arm"
	default:
		return fmt.Errorf("unexpected Pi processor: %s", strings.TrimSpace(out))
	}
	m.mu.Lock()
	m.st.PiArch = arch
	m.mu.Unlock()
	m.markPi("connect", arch)
	c.OK("signed in to %s@%s (linux/%s)", user, host, arch)
	return nil
}

const unit = `[Unit]
Description=KorIoT hub
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=/usr/local/bin/korhub -data /var/lib/koriot -name "Raspberry Pi"
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
`

func (m *Manager) stageInstall(c *labapp.Ctx) error {
	if !m.piDone("connect") {
		return errors.New("run “Connect” first")
	}
	m.mu.Lock()
	arch := m.st.PiArch
	m.mu.Unlock()
	bin, err := korhubBinary(arch)
	if err != nil {
		return err
	}
	tmp := filepath.Join(m.dir, "korhub-linux-"+arch)
	if err := os.WriteFile(tmp, bin, 0o755); err != nil {
		return err
	}
	defer os.Remove(tmp)
	scp, err := sshTool("scp")
	if err != nil {
		return err
	}
	host, user := m.piTarget()
	c.Progress(0.2, "copying the hub program to the Pi")
	if _, err := c.Exec(labapp.RunOpts{Timeout: 5 * time.Minute}, scp, append(m.sshArgs(), tmp, user+"@"+host+":/tmp/korhub.new")...); err != nil {
		return fmt.Errorf("could not copy the hub program: %w", err)
	}
	c.Progress(0.6, "installing the service")
	script := strings.Join([]string{
		"set -e",
		"sudo install -m 755 /tmp/korhub.new /usr/local/bin/korhub",
		"rm -f /tmp/korhub.new",
		"sudo mkdir -p /var/lib/koriot",
		"printf '%s' '" + strings.ReplaceAll(unit, "'", "'\\''") + "' | sudo tee /etc/systemd/system/korhub.service >/dev/null",
		"sudo systemctl daemon-reload",
		"sudo systemctl enable korhub >/dev/null 2>&1",
		"sudo systemctl restart korhub",
		"sleep 2",
		"systemctl is-active korhub",
	}, "\n")
	out, err := m.ssh(c, 2*time.Minute, false, script)
	if err != nil || !strings.Contains(out, "active") {
		m.ssh(c, 30*time.Second, false, "sudo journalctl -u korhub -n 30 --no-pager")
		return fmt.Errorf("the hub service did not start (see the terminal): %v", err)
	}
	c.Progress(0.9, "checking the hub answers")
	for i := 0; i < 10; i++ {
		conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, fmt.Sprint(HubPort)), 2*time.Second)
		if err == nil {
			conn.Close()
			m.markPi("install", hub.Version)
			c.OK("the KorIoT hub %s is running on the Pi and starts at every boot", hub.Version)
			return nil
		}
		c.Sleep(time.Second)
	}
	return fmt.Errorf("the hub runs but port %d does not answer from this PC: check the Pi has no firewall blocking it", HubPort)
}

func (m *Manager) stagePair(c *labapp.Ctx) error {
	if !m.piDone("install") {
		return errors.New("run “Install the hub” first")
	}
	out, err := m.ssh(c, time.Minute, true, fmt.Sprintf("sudo /usr/local/bin/korhub pair -data /var/lib/koriot -addr :%d", HubPort))
	if err != nil {
		return fmt.Errorf("could not read the Pi's pairing link: %w", err)
	}
	var link string
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "koriot://pair?") {
			link = strings.TrimSpace(l)
		}
	}
	r, err := ParsePairLink(link)
	if err != nil {
		return err
	}
	host, user := m.piTarget()
	// the Pi reports its own IP; prefer it, it does not depend on .local name resolution
	r.Host, r.User = host, user
	r, err = m.Pair(c.Context(), r)
	if err != nil {
		return err
	}
	c.OK("paired with %s at %s", r.Name, r.Addr)
	ans, err := c.Ask("choice", "Make the Raspberry Pi the hub?",
		"The Pi is paired. From now on, one hub should control the devices.\n\n• Send this PC's home and switch to the Pi: the Pi gets your rooms, devices (with their keys) and automations, and controls them from now on. This PC keeps a copy and can take over if the Pi goes down.\n• Keep this PC as the hub: the Pi stays paired but idle; you can switch any time in the Hubs tab.",
		"Send my home and switch to the Pi", "Keep this PC as the hub")
	if err != nil {
		return err
	}
	if ans == "Send my home and switch to the Pi" {
		ctx, cancel := context.WithTimeout(c.Context(), 20*time.Second)
		defer cancel()
		if _, err := m.Push(ctx, r.ID); err != nil {
			return fmt.Errorf("could not send your home to the Pi: %w", err)
		}
		if err := m.Activate(r.ID); err != nil {
			return err
		}
		c.OK("the Raspberry Pi now controls your home")
	}
	m.markPi("pair", r.ID)
	return nil
}
