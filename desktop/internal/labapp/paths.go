package labapp

import (
	"os"
	"path/filepath"
	"runtime"
)

// Paths is where the lab keeps everything it downloads. Nothing is installed
// system-wide: deleting Root removes the whole lab.
type Paths struct {
	Root     string // %LOCALAPPDATA%\KorIoT\lab
	Tools    string // portable tools (JRE, uv, jadx, zadig)
	SDK      string // Android SDK root
	AVDHome  string // AVD folder (ANDROID_AVD_HOME)
	Python   string // uv-managed Python installs
	Venv     string // virtualenv with mitmproxy, frida, bumble
	Cache    string // downloads
	Scripts  string // extracted lab scripts
	Captures string // capture sessions (Documents\KorIoT\captures)
	State    string // state.json
}

func DefaultPaths() Paths {
	base := os.Getenv("KORIOT_LAB_HOME")
	if base == "" {
		if runtime.GOOS == "windows" {
			base = filepath.Join(os.Getenv("LOCALAPPDATA"), "KorIoT", "lab")
		} else {
			home, _ := os.UserHomeDir()
			base = filepath.Join(home, ".local", "share", "koriot", "lab")
		}
	}
	home, _ := os.UserHomeDir()
	captures := os.Getenv("KORIOT_CAPTURES")
	if captures == "" {
		captures = filepath.Join(home, "Documents", "KorIoT", "captures")
	}
	return Paths{
		Root:     base,
		Tools:    filepath.Join(base, "tools"),
		SDK:      filepath.Join(base, "android-sdk"),
		AVDHome:  filepath.Join(base, "avd"),
		Python:   filepath.Join(base, "python"),
		Venv:     filepath.Join(base, "venv"),
		Cache:    filepath.Join(base, "cache"),
		Scripts:  filepath.Join(base, "scripts"),
		Captures: captures,
		State:    filepath.Join(base, "state.json"),
	}
}

func (p Paths) Ensure() error {
	for _, d := range []string{p.Root, p.Tools, p.SDK, p.AVDHome, p.Python, p.Cache, p.Scripts, p.Captures} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	return nil
}

func exe(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func bat(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".bat"
	}
	return name
}

func (p Paths) JRE() string      { return filepath.Join(p.Tools, "jre") }
func (p Paths) Java() string     { return filepath.Join(p.JRE(), "bin", exe("java")) }
func (p Paths) UV() string       { return filepath.Join(p.Tools, "uv", exe("uv")) }
func (p Paths) ADB() string      { return filepath.Join(p.SDK, "platform-tools", exe("adb")) }
func (p Paths) Emulator() string { return filepath.Join(p.SDK, "emulator", exe("emulator")) }
func (p Paths) SDKManager() string {
	return filepath.Join(p.SDK, "cmdline-tools", "latest", "bin", bat("sdkmanager"))
}
func (p Paths) AVDManager() string {
	return filepath.Join(p.SDK, "cmdline-tools", "latest", "bin", bat("avdmanager"))
}

func (p Paths) VenvBin(name string) string {
	if runtime.GOOS == "windows" {
		return filepath.Join(p.Venv, "Scripts", exe(name))
	}
	return filepath.Join(p.Venv, "bin", name)
}

func (p Paths) VenvPython() string { return p.VenvBin("python") }

func (p Paths) MitmConf() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".mitmproxy")
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
