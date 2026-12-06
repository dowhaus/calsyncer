// Package config loads and validates the application configuration.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/dowhaus/appconf"
	"github.com/dowhaus/sets"
)

// Config is the top-level configuration structure.
type Config struct {
	Destination DestinationConfig `json:"destination"`
	Sources     []SourceConfig    `json:"sources"`
	// Timezone is an IANA timezone name (e.g. "America/Los_Angeles") used to
	// determine calendar day boundaries when splitting multi-day events. Defaults
	// to the system local timezone if omitted, but setting it explicitly is
	// recommended when running in a Docker container where the system timezone
	// may not match the user's calendar timezone.
	Timezone string `json:"timezone,omitempty"`
}

// DestinationConfig is the CalDAV calendar that events are written into.
type DestinationConfig struct {
	URL          string `json:"url"`
	Username     string `json:"username"`
	Password     string `json:"password"`
	CalendarName string `json:"calendarName"`
}

// SourceConfig describes a single iCal feed to sync.
type SourceConfig struct {
	// Name is a short stable identifier (e.g. "oncall"). It is stored on every
	// synced event as an ownership tag. Do not rename after the first sync.
	Name string `json:"name"`

	// Type must be "ical".
	Type string `json:"type"`

	// URL is the .ics subscription URL.
	URL string `json:"url"`

	// Emoji is an optional prefix prepended to every event title (e.g. "🔴").
	Emoji string `json:"emoji,omitempty"`

	// Transforms are applied in order before events are written to the destination.
	Transforms []TransformConfig `json:"transforms,omitempty"`

	// IgnoreAllDayBusy drops all-day events whose summary is exactly "Busy" —
	// the placeholder Google/Outlook export for calendars shared with
	// free/busy-only visibility. These carry no real information, so most
	// users don't want them synced.
	IgnoreAllDayBusy bool `json:"ignoreAllDayBusy,omitempty"`
}

// TransformConfig is a rule applied to events from a source before syncing.
// whenSummary and whenSummaryContains are optional match conditions; if neither
// is set the rule applies to every event. Rules are evaluated in order.
type TransformConfig struct {
	WhenSummary         string `json:"whenSummary,omitempty"`         // exact title match
	WhenSummaryContains string `json:"whenSummaryContains,omitempty"` // case-insensitive substring match
	SetSummary          string `json:"setSummary,omitempty"`          // replace the event title
	Skip                bool   `json:"skip,omitempty"`                // drop the event entirely
}

// LoadConfig reads, parses, and validates the config file at path via appconf.
func LoadConfig(path string) (*Config, error) {
	appCfg := appconf.New(appconf.WithEnvPrefix("CALSYNCER"))
	if err := appCfg.LoadFile(path); err != nil {
		return nil, fmt.Errorf("reading config file: %w", err)
	}
	return FromAppConf(appCfg)
}

// FromAppConf unmarshals and validates Config from an appconf.Config instance.
func FromAppConf(appCfg *appconf.Config) (*Config, error) {
	if appCfg == nil {
		return nil, errors.New("appconf config is required")
	}

	cfg := Config{
		Destination: DestinationConfig{
			URL:          appCfg.GetString("destination.url"),
			Username:     appCfg.GetString("destination.username"),
			Password:     appCfg.GetString("destination.password"),
			CalendarName: appCfg.GetString("destination.calendarName"),
		},
		Timezone: appCfg.GetString("timezone"),
	}

	if raw, ok := appCfg.Get("sources"); ok && raw != nil {
		var data []byte
		if str, isStr := raw.(string); isStr {
			data = []byte(str)
		} else {
			var err error
			data, err = json.Marshal(raw)
			if err != nil {
				return nil, fmt.Errorf("encoding sources config: %w", err)
			}
		}
		if err := json.Unmarshal(data, &cfg.Sources); err != nil {
			return nil, fmt.Errorf("parsing sources config: %w", err)
		}
	}

	if err := cfg.validate(); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}

	return &cfg, nil
}

// LoadFromAppConfOrFile loads fallbackPath into appCfg when no --config file
// or destination.url is already set, then unmarshals and validates Config.
func LoadFromAppConfOrFile(appCfg *appconf.Config, fallbackPath string) (*Config, error) {
	if appCfg == nil {
		return nil, errors.New("appconf config is required")
	}

	if fallbackPath != "" && appCfg.GetString("config") == "" && appCfg.GetString("destination.url") == "" {
		if _, err := os.Stat(fallbackPath); err == nil {
			if err := appCfg.LoadFile(fallbackPath); err != nil {
				return nil, fmt.Errorf("reading config file: %w", err)
			}
		}
	}

	return FromAppConf(appCfg)
}

// Location returns the timezone to use for calendar day-boundary calculations.
// Returns time.Local if Timezone is not configured.
func (c *Config) Location() (*time.Location, error) {
	if c.Timezone == "" {
		return time.Local, nil
	}
	loc, err := time.LoadLocation(c.Timezone)
	if err != nil {
		return nil, fmt.Errorf("invalid timezone %q: %w", c.Timezone, err)
	}
	return loc, nil
}

func (c *Config) validate() error {
	d := c.Destination
	if d.URL == "" {
		return errors.New("destination.url is required")
	}
	if d.Username == "" {
		return errors.New("destination.username is required")
	}
	if d.Password == "" {
		return errors.New("destination.password is required")
	}
	if d.CalendarName == "" {
		return errors.New("destination.calendarName is required")
	}

	if c.Timezone != "" {
		if _, err := time.LoadLocation(c.Timezone); err != nil {
			return fmt.Errorf("invalid timezone %q: %w", c.Timezone, err)
		}
	}

	names := sets.New[string]()
	for i, s := range c.Sources {
		if s.Name == "" {
			return fmt.Errorf("sources[%d].name is required", i)
		}
		if names.Contains(s.Name) {
			return fmt.Errorf("sources[%d].name %q is duplicated", i, s.Name)
		}
		names.Add(s.Name)

		if s.Type != "ical" {
			return fmt.Errorf("sources[%d] (%s): unsupported type %q (only \"ical\" is supported)", i, s.Name, s.Type)
		}
		if s.URL == "" {
			return fmt.Errorf("sources[%d] (%s): url is required", i, s.Name)
		}
	}
	return nil
}
