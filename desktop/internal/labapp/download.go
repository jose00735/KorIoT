package labapp

import (
	"archive/zip"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var httpClient = &http.Client{Timeout: 0, Transport: http.DefaultTransport}

const userAgent = "KorIoT-Lab/0.1 (+https://github.com/jose00735/koriot)"

func (c *Ctx) get(url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(c.ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	if strings.Contains(url, "api.github.com") {
		req.Header.Set("Accept", "application/vnd.github+json")
		if tok := os.Getenv("GITHUB_TOKEN"); tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		resp.Body.Close()
		if resp.StatusCode == 403 && strings.Contains(url, "api.github.com") {
			return nil, fmt.Errorf("GitHub API rate limit reached (HTTP 403); wait a while or set GITHUB_TOKEN")
		}
		return nil, fmt.Errorf("GET %s: HTTP %d", url, resp.StatusCode)
	}
	return resp, nil
}

// fetch downloads a small document (index, API response).
func (c *Ctx) fetch(url string) ([]byte, error) {
	c.log("cmd", "> GET "+url)
	resp, err := c.get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(io.LimitReader(resp.Body, 32<<20))
}

func (c *Ctx) fetchJSON(url string, v any) error {
	data, err := c.fetch(url)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

// Asset is a file the recipe downloads.
type Asset struct {
	Name    string
	URL     string
	Size    int64
	SHA1    string
	SHA256  string
	Version string
	Notes   string
}

func human(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.0f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

// Download saves an asset into the cache (reused when the checksum matches)
// and returns its path. Progress goes to the stage bar.
func (c *Ctx) Download(a Asset) (string, error) {
	dst := filepath.Join(c.e.paths.Cache, a.Name)
	if exists(dst) && c.verify(dst, a) == nil {
		c.Info("using cached %s", a.Name)
		return dst, nil
	}
	c.Info("downloading %s%s", a.Name, map[bool]string{true: " (" + human(a.Size) + ")", false: ""}[a.Size > 0])
	c.log("cmd", "> GET "+a.URL)
	resp, err := c.get(a.URL)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	total := a.Size
	if total <= 0 {
		total = resp.ContentLength
	}
	part := dst + ".part"
	f, err := os.Create(part)
	if err != nil {
		return "", err
	}
	var done int64
	buf := make([]byte, 256<<10)
	last := time.Now()
	lastLog := time.Now()
	started := time.Now()
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				f.Close()
				return "", werr
			}
			done += int64(n)
		}
		if time.Since(last) > 300*time.Millisecond || rerr != nil {
			last = time.Now()
			speed := float64(done) / time.Since(started).Seconds()
			label := fmt.Sprintf("%s  %s", a.Name, human(done))
			p := 0.0
			if total > 0 {
				p = float64(done) / float64(total)
				label = fmt.Sprintf("%s  %s / %s  ·  %s/s", a.Name, human(done), human(total), human(int64(speed)))
			}
			c.Progress(p, label)
			if time.Since(lastLog) > 5*time.Second {
				lastLog = time.Now()
				c.log("out", label)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			f.Close()
			return "", rerr
		}
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	if err := c.verify(part, a); err != nil {
		os.Remove(part)
		return "", err
	}
	if err := os.Rename(part, dst); err != nil {
		return "", err
	}
	c.OK("downloaded %s (%s)", a.Name, human(done))
	return dst, nil
}

func (c *Ctx) verify(path string, a Asset) error {
	var h hash.Hash
	var want string
	switch {
	case a.SHA256 != "":
		h, want = sha256.New(), strings.ToLower(a.SHA256)
	case a.SHA1 != "":
		h, want = sha1.New(), strings.ToLower(a.SHA1)
	default:
		if a.Size > 0 {
			st, err := os.Stat(path)
			if err != nil || st.Size() != a.Size {
				return fmt.Errorf("%s: size mismatch", a.Name)
			}
		}
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return fmt.Errorf("%s: checksum mismatch (got %s, want %s)", a.Name, got, want)
	}
	c.log("info", "checksum ok for "+a.Name)
	return nil
}

// Unzip extracts archive into dir (created fresh). When strip is true and the
// archive has a single top folder, its contents land directly in dir.
func (c *Ctx) Unzip(archive, dir string, strip bool) error {
	c.Info("extracting %s", filepath.Base(archive))
	r, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer r.Close()
	prefix := ""
	if strip {
		top := map[string]bool{}
		for _, f := range r.File {
			top[strings.SplitN(strings.TrimPrefix(f.Name, "/"), "/", 2)[0]] = true
		}
		if len(top) == 1 {
			for k := range top {
				prefix = k + "/"
			}
		}
	}
	tmp := dir + ".extract"
	os.RemoveAll(tmp)
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		return err
	}
	total := len(r.File)
	for i, f := range r.File {
		if c.ctx.Err() != nil {
			return c.ctx.Err()
		}
		name := strings.TrimPrefix(f.Name, prefix)
		if name == "" {
			continue
		}
		target := filepath.Join(tmp, filepath.FromSlash(name))
		if !strings.HasPrefix(target, filepath.Clean(tmp)+string(os.PathSeparator)) {
			return fmt.Errorf("unsafe path in archive: %s", f.Name)
		}
		if f.FileInfo().IsDir() {
			os.MkdirAll(target, 0o755)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		mode := f.Mode().Perm() | 0o600
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			rc.Close()
			return err
		}
		_, err = io.Copy(out, rc)
		rc.Close()
		out.Close()
		if err != nil {
			return err
		}
		if i%50 == 0 {
			c.Progress(float64(i)/float64(total), fmt.Sprintf("extracting %s  %d/%d files", filepath.Base(archive), i, total))
		}
	}
	os.RemoveAll(dir)
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	return os.Rename(tmp, dir)
}
