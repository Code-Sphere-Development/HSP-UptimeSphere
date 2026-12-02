package main

import (
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"
)

// config is the plugin configuration (plugin/schema.json), with defaults
// applied. It is comparable: ConfigChanged compares old and new.
type config struct {
	BaseURL       string // scheme://host[:port], no path
	Token         string
	VerifyTLS     bool
	PollSeconds   int
	DetailMinutes int
}

const (
	defaultPollSeconds   = 60
	minPollSeconds       = 30
	maxPollSeconds       = 3600
	defaultDetailMinutes = 30
	minDetailMinutes     = 5
	maxDetailMinutes     = 360
)

// normalizeBaseURL reduces what the user typed to scheme://host[:port], like
// the Home Assistant integration: a missing scheme becomes https, a path (also
// a pasted /api/v1), query and fragment are dropped. Credentials in the URL
// are refused.
func normalizeBaseURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("configuration: base_url is required")
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Hostname() == "" {
		return "", errors.New("configuration: base_url must be an http or https URL")
	}
	if u.User != nil {
		return "", errors.New("configuration: base_url must not contain credentials")
	}
	return u.Scheme + "://" + u.Host, nil
}

// parseConfig validates the configuration. The errors never contain the
// token.
func parseConfig(raw json.RawMessage) (config, error) {
	var in struct {
		BaseURL       string `json:"base_url"`
		Token         string `json:"token"`
		VerifyTLS     *bool  `json:"verify_tls"`
		PollSeconds   *int   `json:"poll_seconds"`
		DetailMinutes *int   `json:"detail_minutes"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &in); err != nil {
			return config{}, errors.New("configuration is not a JSON object of the expected shape")
		}
	}
	c := config{Token: strings.TrimSpace(in.Token), VerifyTLS: true,
		PollSeconds: defaultPollSeconds, DetailMinutes: defaultDetailMinutes}
	if c.Token == "" {
		return config{}, errors.New("configuration: base_url and token are required")
	}
	base, err := normalizeBaseURL(in.BaseURL)
	if err != nil {
		return config{}, err
	}
	c.BaseURL = base
	if in.VerifyTLS != nil {
		c.VerifyTLS = *in.VerifyTLS
	}
	if p := in.PollSeconds; p != nil {
		if *p < minPollSeconds || *p > maxPollSeconds {
			return config{}, errors.New("configuration: poll_seconds must be between 30 and 3600")
		}
		c.PollSeconds = *p
	}
	if d := in.DetailMinutes; d != nil {
		if *d < minDetailMinutes || *d > maxDetailMinutes {
			return config{}, errors.New("configuration: detail_minutes must be between 5 and 360")
		}
		c.DetailMinutes = *d
	}
	return c, nil
}

func (c config) pollEvery() time.Duration   { return time.Duration(c.PollSeconds) * time.Second }
func (c config) detailEvery() time.Duration { return time.Duration(c.DetailMinutes) * time.Minute }
