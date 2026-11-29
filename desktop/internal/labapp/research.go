package labapp

import (
	"encoding/xml"
	"fmt"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

// The lab never hard-codes download links: each tool is "researched" from its
// publisher's own index at run time, so the newest build (and its checksum)
// is used.

const androidRepo = "https://dl.google.com/android/repository/"

type sdkRepo struct {
	Packages []struct {
		Path     string `xml:"path,attr"`
		Obsolete string `xml:"obsolete,attr"`
		Archives []struct {
			Size     int64  `xml:"complete>size"`
			Checksum string `xml:"complete>checksum"`
			URL      string `xml:"complete>url"`
			HostOS   string `xml:"host-os"`
			HostArch string `xml:"host-arch"`
		} `xml:"archives>archive"`
	} `xml:"remotePackage"`
}

func hostOS() string {
	switch runtime.GOOS {
	case "darwin":
		return "macosx"
	default:
		return runtime.GOOS
	}
}

// researchCmdlineTools finds the newest Android command-line tools for this OS.
func (c *Ctx) researchCmdlineTools() (Asset, error) {
	c.Info("researching the latest Android SDK command-line tools…")
	data, err := c.fetch(androidRepo + "repository2-3.xml")
	if err != nil {
		return Asset{}, err
	}
	var repo sdkRepo
	if err := xml.Unmarshal(data, &repo); err != nil {
		return Asset{}, fmt.Errorf("parse Android repository index: %w", err)
	}
	for _, p := range repo.Packages {
		if p.Path != "cmdline-tools;latest" {
			continue
		}
		for _, a := range p.Archives {
			if a.HostOS != hostOS() {
				continue
			}
			wantArch := map[string]string{"amd64": "x64", "arm64": "aarch64"}[runtime.GOARCH]
			if a.HostArch != "" && a.HostArch != wantArch {
				continue
			}
			c.OK("found %s (%s, sha1 %s)", a.URL, human(a.Size), short(a.Checksum))
			return Asset{Name: a.URL, URL: androidRepo + a.URL, Size: a.Size, SHA1: a.Checksum}, nil
		}
	}
	return Asset{}, fmt.Errorf("no cmdline-tools archive for %s in the Android index", hostOS())
}

// researchJRE finds the newest Eclipse Temurin 17 JRE (sdkmanager needs Java 17+).
func (c *Ctx) researchJRE() (Asset, error) {
	c.Info("researching the latest Eclipse Temurin 17 JRE…")
	osName := map[string]string{"windows": "windows", "darwin": "mac"}[runtime.GOOS]
	if osName == "" {
		osName = "linux"
	}
	arch := map[string]string{"amd64": "x64", "arm64": "aarch64"}[runtime.GOARCH]
	url := fmt.Sprintf("https://api.adoptium.net/v3/assets/latest/17/hotspot?architecture=%s&image_type=jre&os=%s&vendor=eclipse", arch, osName)
	var res []struct {
		Binary struct {
			Package struct {
				Name     string `json:"name"`
				Link     string `json:"link"`
				Checksum string `json:"checksum"`
				Size     int64  `json:"size"`
			} `json:"package"`
		} `json:"binary"`
		Version struct {
			Semver string `json:"semver"`
		} `json:"version"`
	}
	if err := c.fetchJSON(url, &res); err != nil {
		return Asset{}, err
	}
	for _, r := range res {
		p := r.Binary.Package
		if strings.HasSuffix(p.Name, ".zip") || (runtime.GOOS != "windows" && strings.HasSuffix(p.Name, ".tar.gz")) {
			c.OK("found Temurin %s: %s (%s)", r.Version.Semver, p.Name, human(p.Size))
			return Asset{Name: p.Name, URL: p.Link, Size: p.Size, SHA256: p.Checksum, Version: r.Version.Semver}, nil
		}
	}
	return Asset{}, fmt.Errorf("no Temurin 17 JRE zip found")
}

type ghRelease struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name   string `json:"name"`
		URL    string `json:"browser_download_url"`
		Size   int64  `json:"size"`
		Digest string `json:"digest"`
	} `json:"assets"`
}

// researchGitHub finds the newest release asset of owner/repo whose name matches.
func (c *Ctx) researchGitHub(repo string, match *regexp.Regexp) (Asset, error) {
	c.Info("researching the latest %s release…", repo)
	var rel ghRelease
	if err := c.fetchJSON("https://api.github.com/repos/"+repo+"/releases/latest", &rel); err != nil {
		return Asset{}, err
	}
	for _, a := range rel.Assets {
		if !match.MatchString(a.Name) {
			continue
		}
		asset := Asset{Name: a.Name, URL: a.URL, Size: a.Size, Version: rel.TagName}
		if strings.HasPrefix(a.Digest, "sha256:") {
			asset.SHA256 = strings.TrimPrefix(a.Digest, "sha256:")
		}
		c.OK("found %s %s: %s (%s)", repo, rel.TagName, a.Name, human(a.Size))
		return asset, nil
	}
	names := []string{}
	for _, a := range rel.Assets {
		names = append(names, a.Name)
	}
	return Asset{}, fmt.Errorf("%s %s has no asset matching %s (assets: %s)", repo, rel.TagName, match, strings.Join(names, ", "))
}

func uvAssetPattern() *regexp.Regexp {
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "windows/arm64":
		return regexp.MustCompile(`^uv-aarch64-pc-windows-msvc\.zip$`)
	case "windows/amd64":
		return regexp.MustCompile(`^uv-x86_64-pc-windows-msvc\.zip$`)
	case "darwin/arm64":
		return regexp.MustCompile(`^uv-aarch64-apple-darwin\.tar\.gz$`)
	case "darwin/amd64":
		return regexp.MustCompile(`^uv-x86_64-apple-darwin\.tar\.gz$`)
	}
	return regexp.MustCompile(`^uv-x86_64-unknown-linux-gnu\.tar\.gz$`)
}

var wgAPK = regexp.MustCompile(`com\.wireguard\.android-(\d+)\.(\d+)\.(\d+)\.apk`)

// researchWireGuard finds the newest WireGuard Android client on its official download site.
func (c *Ctx) researchWireGuard() (Asset, error) {
	c.Info("researching the latest WireGuard Android client…")
	const base = "https://download.wireguard.com/android-client/"
	data, err := c.fetch(base)
	if err != nil {
		return Asset{}, err
	}
	type ver struct {
		name string
		v    [3]int
	}
	var all []ver
	seen := map[string]bool{}
	for _, m := range wgAPK.FindAllStringSubmatch(string(data), -1) {
		if seen[m[0]] {
			continue
		}
		seen[m[0]] = true
		var v ver
		v.name = m[0]
		for i := 0; i < 3; i++ {
			v.v[i], _ = strconv.Atoi(m[i+1])
		}
		all = append(all, v)
	}
	if len(all) == 0 {
		return Asset{}, fmt.Errorf("no APK listed at %s", base)
	}
	sort.Slice(all, func(i, j int) bool {
		for k := 0; k < 3; k++ {
			if all[i].v[k] != all[j].v[k] {
				return all[i].v[k] > all[j].v[k]
			}
		}
		return false
	})
	c.OK("found %s", all[0].name)
	return Asset{Name: all[0].name, URL: base + all[0].name}, nil
}

func short(s string) string {
	if len(s) > 12 {
		return s[:12] + "…"
	}
	return s
}
