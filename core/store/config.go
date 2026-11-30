// Package store holds the hub's versioned configuration. One JSON file is the
// whole home: rooms, devices (with their keys), automations and settings. The
// version increases on every change; a writer must name the version it read,
// so two apps never silently overwrite each other.
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// Config is the whole home.
type Config struct {
	Version   int64          `json:"version"`
	UpdatedAt time.Time      `json:"updated_at"`
	UpdatedBy string         `json:"updated_by,omitempty"`
	Home      Home           `json:"home"`
	Rooms     []string       `json:"rooms"`
	Devices   []DeviceConfig `json:"devices"`
	Rules     []Rule         `json:"rules"`
	Remote    Remote         `json:"remote"`
}

// Home holds household-wide settings.
type Home struct {
	Name     string  `json:"name"`
	Tariff   float64 `json:"tariff"`   // price per kWh
	Currency string  `json:"currency"` // e.g. COP
}

// Remote is Settings › Remote access.
type Remote struct {
	Mode          string `json:"mode"`           // "own" (default) or "vendor"
	CloudFallback bool   `json:"cloud_fallback"` // own setup: use vendor clouds when the hub is offline
}

// DeviceConfig is one device as configured. Key is a secret.
type DeviceConfig struct {
	ID       string            `json:"id"`
	Name     string            `json:"name"`
	Room     string            `json:"room,omitempty"`
	Plugin   string            `json:"plugin"`
	Address  string            `json:"address,omitempty"`
	RemoteID string            `json:"remote_id,omitempty"`
	Key      string            `json:"key,omitempty"`
	Version  string            `json:"version,omitempty"`
	Options  map[string]string `json:"options,omitempty"`
	Disabled bool              `json:"disabled,omitempty"`
	// Host is the phone that reaches this device for the hub (a family
	// member's phone near it): the hub sends orders through the bus and the
	// phone talks to the device. Empty: the hub reaches it itself.
	Host string `json:"host,omitempty"`
}

// Rule is an automation.
type Rule struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Enabled  bool   `json:"enabled"`
	Kind     string `json:"kind"` // "schedule" or "max_on"
	DeviceID string `json:"device_id"`
	At       string `json:"at,omitempty"`      // schedule: "HH:MM" local time
	Days     []int  `json:"days,omitempty"`    // schedule: 0=Sunday … 6; empty = every day
	Action   string `json:"action,omitempty"`  // schedule: "on", "off", "toggle"
	Minutes  int    `json:"minutes,omitempty"` // max_on
}

// ErrConflict means the config changed since the writer read it.
var ErrConflict = errors.New("the configuration changed elsewhere; reload and try again")

// Default is a new, empty home.
func Default() Config {
	return Config{Version: 1, UpdatedAt: time.Now().UTC(), Home: Home{Name: "Home", Tariff: 900, Currency: "COP"},
		Rooms: []string{"Living room", "Bedroom", "Kitchen"}, Remote: Remote{Mode: "own"}}
}

// Store is a config file guarded by a version.
type Store struct {
	mu   sync.Mutex
	path string
	cfg  Config
}

// Open loads path, creating a default config if it does not exist.
func Open(path string) (*Store, error) {
	s := &Store{path: path}
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		s.cfg = Default()
		return s, s.save()
	case err != nil:
		return nil, err
	}
	if err := json.Unmarshal(data, &s.cfg); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	s.cfg.normalize()
	return s, nil
}

func (c *Config) normalize() {
	if c.Remote.Mode == "" {
		c.Remote.Mode = "own"
	}
	if c.Home.Currency == "" {
		c.Home.Currency = "COP"
	}
	if c.Rooms == nil {
		c.Rooms = []string{}
	}
	if c.Devices == nil {
		c.Devices = []DeviceConfig{}
	}
	if c.Rules == nil {
		c.Rules = []Rule{}
	}
}

// Get returns a copy of the config.
func (s *Store) Get() Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.Clone()
}

// Clone deep-copies the config.
func (c Config) Clone() Config {
	data, _ := json.Marshal(c)
	var out Config
	json.Unmarshal(data, &out)
	out.normalize()
	return out
}

// Update applies fn to a copy and saves it with the next version. base is the
// version the caller read; 0 skips the check (the hub's own edits).
func (s *Store) Update(base int64, by string, fn func(*Config) error) (Config, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if base != 0 && base != s.cfg.Version {
		return s.cfg.Clone(), ErrConflict
	}
	next := s.cfg.Clone()
	if err := fn(&next); err != nil {
		return s.cfg.Clone(), err
	}
	if err := next.Validate(); err != nil {
		return s.cfg.Clone(), err
	}
	next.Version = s.cfg.Version + 1
	next.UpdatedAt = time.Now().UTC()
	next.UpdatedBy = by
	prev := s.cfg
	s.cfg = next
	if err := s.save(); err != nil {
		s.cfg = prev
		return prev.Clone(), err
	}
	return next.Clone(), nil
}

// Replace installs a whole config (deploy from the PC, or a follower mirroring
// its leader). It keeps the higher version so versions never go backwards.
func (s *Store) Replace(c Config, by string) (Config, error) {
	if err := c.Validate(); err != nil {
		return s.Get(), err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c = c.Clone()
	if c.Version <= s.cfg.Version {
		c.Version = s.cfg.Version + 1
	}
	c.UpdatedAt = time.Now().UTC()
	c.UpdatedBy = by
	prev := s.cfg
	s.cfg = c
	if err := s.save(); err != nil {
		s.cfg = prev
		return prev.Clone(), err
	}
	return c.Clone(), nil
}

// Validate checks ids and references.
func (c *Config) Validate() error {
	ids := map[string]bool{}
	for _, d := range c.Devices {
		if d.ID == "" || d.Plugin == "" {
			return errors.New("every device needs an id and a plugin")
		}
		if ids[d.ID] {
			return fmt.Errorf("duplicate device id %q", d.ID)
		}
		ids[d.ID] = true
	}
	for _, r := range c.Rules {
		if r.Kind != "schedule" && r.Kind != "max_on" {
			return fmt.Errorf("rule %q: unknown kind %q", r.Name, r.Kind)
		}
		if !ids[r.DeviceID] {
			return fmt.Errorf("rule %q: unknown device %q", r.Name, r.DeviceID)
		}
		if r.Kind == "schedule" {
			if _, err := time.Parse("15:04", r.At); err != nil {
				return fmt.Errorf("rule %q: time must be HH:MM", r.Name)
			}
		}
		if r.Kind == "max_on" && r.Minutes <= 0 {
			return fmt.Errorf("rule %q: minutes must be positive", r.Name)
		}
	}
	if c.Remote.Mode != "own" && c.Remote.Mode != "vendor" {
		return fmt.Errorf("remote access mode must be own or vendor")
	}
	return nil
}

// Device finds a device config.
func (c *Config) Device(id string) (DeviceConfig, bool) {
	for _, d := range c.Devices {
		if d.ID == id {
			return d, true
		}
	}
	return DeviceConfig{}, false
}

// Redacted returns a copy without device keys (for followers that only display).
func (c Config) Redacted() Config {
	out := c.Clone()
	for i := range out.Devices {
		if out.Devices[i].Key != "" {
			out.Devices[i].Key = "••••"
		}
	}
	return out
}

// SortedRooms lists rooms used by devices plus configured rooms.
func (c *Config) SortedRooms() []string {
	seen := map[string]bool{}
	var out []string
	for _, r := range c.Rooms {
		if !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	var extra []string
	for _, d := range c.Devices {
		if d.Room != "" && !seen[d.Room] {
			seen[d.Room] = true
			extra = append(extra, d.Room)
		}
	}
	sort.Strings(extra)
	return append(out, extra...)
}

func (s *Store) save() error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s.cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}
