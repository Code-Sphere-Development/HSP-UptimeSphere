package main

import (
	"encoding/json"
	"net/url"
	"sort"
	"strconv"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

const (
	manufacturer = "Code-Sphere Development"

	instanceID = "instance"

	typeHTTP  = "http"
	typeHTTPS = "https"
)

// The seven states of a monitor (App\Enums\MonitorStatus in the backend).
const (
	statusUnknown     = "unknown"
	statusPending     = "pending"
	statusUp          = "up"
	statusDown        = "down"
	statusWarning     = "warning"
	statusPaused      = "paused"
	statusMaintenance = "maintenance"
)

var monitorStatuses = []string{statusUnknown, statusPending, statusUp, statusDown, statusWarning, statusPaused, statusMaintenance}

func knownStatus(s string) bool {
	for _, k := range monitorStatuses {
		if s == k {
			return true
		}
	}
	return false
}

// eventNames are the names of the status-change event: the new status. The
// transient states pending and unknown never are one.
var eventNames = []string{statusDown, statusUp, statusWarning, statusPaused, statusMaintenance}

// transient states are bookkeeping the backend passes through on every retry
// cycle; a transition from or to one is not reported.
func transient(s string) bool { return s == statusPending || s == statusUnknown }

var uptimePeriods = []string{"24h", "7d", "30d", "90d", "365d"}

// Capability keys of a monitor device.
const (
	keyReachable    = "reachable"
	keyStatus       = "status"
	keyStatusChange = "status_change"
	keyLastChecked  = "last_checked"
	keyNextCheck    = "next_check"
	keyResponseTime = "response_time"
	keySSLDays      = "ssl_expiry_days"

	// One capability per value that also rides along as an attribute of a
	// sensor above (the attributes stay for compatibility).
	keyHTTPStatus   = "http_status"
	keyLastError    = "last_error"
	keySSLExpiresAt = "ssl_expires_at"
	keySSLIssuer    = "ssl_issuer"
	keyTarget       = "target"
	keyLocation     = "location"
	keyCheckInt     = "check_interval"
	keyMonitorType  = "monitor_type"
)

func uptimeKey(period string) string { return "uptime_" + period }

// instanceSensors are the integer counters of the instance device and the
// field of /dashboard each reads.
var instanceSensors = []struct{ key, field string }{
	{"monitors_total", "total"}, {"monitors_online", "online"}, {"monitors_offline", "offline"},
	{"monitors_warning", "warning"}, {"ssl_expiring_soon", "ssl_expiring_soon"},
	{"avg_response_time", "avg_response_time_ms"},
}

const keyAnyDown = "any_monitor_down"

func monitorDeviceID(id int) string   { return "monitor-" + strconv.Itoa(id) }
func capID(device, key string) string { return device + "-" + key }

// monitor is a monitor as the API serializes it. Fields are read leniently:
// a field of an unexpected type counts as missing instead of failing the poll.
type monitor map[string]any

func (m monitor) id() (int, bool) { return asInt(m["id"]) }

func (m monitor) str(key string) string {
	s, _ := m[key].(string)
	return s
}

// name is the display name of the monitor.
func (m monitor) name() string {
	if n := m.str("name"); n != "" {
		return n
	}
	id, _ := m.id()
	return "Monitor " + strconv.Itoa(id)
}

func (m monitor) status() (string, bool) {
	s, ok := m["status"].(string)
	return s, ok && s != ""
}

// target renders what is monitored as a short string. The raw config is never
// exposed: it carries headers, basic-auth names and password sentinels.
func (m monitor) target() string {
	cfg, ok := m["config"].(map[string]any)
	if !ok {
		return ""
	}
	typ := m.str("type")
	if typ == typeHTTP || typ == typeHTTPS {
		u, _ := cfg["url"].(string)
		return stripUserinfo(u)
	}
	host, _ := cfg["host"].(string)
	if host == "" {
		return ""
	}
	switch typ {
	case "tcp", "dns", "smtp", "redis", "mariaDB_mySQL", "postgresql":
		if p, ok := asInt(cfg["port"]); ok && p != 0 {
			return host + ":" + strconv.Itoa(p)
		}
	}
	return host
}

// stripUserinfo removes credentials from a URL (user:password@host).
func stripUserinfo(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User == nil {
		return raw
	}
	u.User = nil
	return u.String()
}

// tags are the names of the monitor's tags, malformed entries ignored.
func (m monitor) tags() []string {
	out := []string{}
	list, _ := m["tags"].([]any)
	for _, t := range list {
		if tm, ok := t.(map[string]any); ok {
			if n, ok := tm["name"].(string); ok {
				out = append(out, n)
			}
		}
	}
	return out
}

// asInt reads an API number as int; booleans, strings and null are missing.
func asInt(v any) (int, bool) {
	f, ok := v.(float64)
	if !ok {
		return 0, false
	}
	return int(f), true
}

func asFloat(v any) (float64, bool) {
	f, ok := v.(float64)
	return f, ok
}

// timestamp parses a Laravel ISO-8601 timestamp (microseconds) and formats it
// as RFC 3339 in UTC, the form the "timestamp" display expects.
func timestamp(v any) (string, bool) {
	s, ok := v.(string)
	if !ok || s == "" {
		return "", false
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return "", false
	}
	return t.UTC().Format(time.RFC3339), true
}

// reachable maps a status to the reachability: online for up and warning,
// offline for down; unknown (ok false) for paused, maintenance, pending,
// unknown and any status the backend adds later. Never a fake "off".
func reachable(status string) (on, ok bool) {
	switch status {
	case statusUp, statusWarning:
		return true, true
	case statusDown:
		return false, true
	}
	return false, false
}

// isHTTPS: only https checks ever carry ssl_info.
func (m monitor) isHTTPS() bool { return m.str("type") == typeHTTPS }

// isHTTP: http and https checks carry an HTTP status code.
func (m monitor) isHTTP() bool { t := m.str("type"); return t == typeHTTP || t == typeHTTPS }

func hostOf(base string) string {
	if u, err := url.Parse(base); err == nil && u.Host != "" {
		return u.Host
	}
	return base
}

// monitorDevice is the device of one monitor with all its capabilities.
func monitorDevice(m monitor, locale string) pluginsdk.Device {
	id, _ := m.id()
	dev := monitorDeviceID(id)
	typ := m.str("type")
	if typ == "" {
		typ = "monitor"
	}
	d := pluginsdk.Device{ExternalID: dev, Name: m.name(), Manufacturer: manufacturer, Model: typ,
		Identifiers: []pluginsdk.Identifier{{Kind: "name", Value: "uptimesphere-" + dev}}}
	add := func(key, typ string, hint string, diagnostic bool, attrs map[string]any) {
		d.Capabilities = append(d.Capabilities, pluginsdk.Capability{ExternalID: capID(dev, key), Key: key,
			Name: text(locale, key), Type: typ, DisplayHint: hint, Diagnostic: diagnostic, Attributes: attrs})
	}
	statusAttrs := map[string]any{"value_labels": statusLabels(locale), "monitor_id": id, "monitor_type": m.str("type"),
		"tags": m.tags(), "target": m.target()}
	if loc := m.str("location"); loc != "" {
		statusAttrs["location"] = loc
	}
	if n, ok := asInt(m["interval_seconds"]); ok {
		statusAttrs["interval_seconds"] = n
	}
	add(keyReachable, pluginsdk.TypeBinarySensor, "", false, nil)
	add(keyStatus, pluginsdk.TypeSensor, "", false, statusAttrs)
	add(keyStatusChange, pluginsdk.TypeEvent, "", false, map[string]any{"events": append([]string{}, eventNames...)})
	add(keyLastChecked, pluginsdk.TypeSensor, "timestamp", false, nil)
	add(keyNextCheck, pluginsdk.TypeSensor, "timestamp", true, nil)
	add(keyResponseTime, pluginsdk.TypeSensor, "", false, map[string]any{"unit": "ms"})
	for _, p := range uptimePeriods {
		// 24 h is the one people put on a dashboard; the longer windows are
		// there but disabled until an administrator enables them.
		add(uptimeKey(p), pluginsdk.TypeSensor, "", p != "24h", map[string]any{"unit": "%"})
	}
	add(keyLastError, pluginsdk.TypeSensor, "", false, nil)
	if m.isHTTP() {
		add(keyHTTPStatus, pluginsdk.TypeSensor, "", true, nil)
	}
	if m.isHTTPS() {
		add(keySSLDays, pluginsdk.TypeSensor, "", true, map[string]any{"unit": "d"})
		add(keySSLExpiresAt, pluginsdk.TypeSensor, "timestamp", false, nil)
		add(keySSLIssuer, pluginsdk.TypeSensor, "", true, map[string]any{"report_on_change": true})
	}
	// Static facts of the monitor, one row each. Only what the API delivers.
	if m.target() != "" {
		add(keyTarget, pluginsdk.TypeSensor, "", true, map[string]any{"report_on_change": true})
	}
	if m.str("location") != "" {
		add(keyLocation, pluginsdk.TypeSensor, "", true, map[string]any{"report_on_change": true})
	}
	if _, ok := asInt(m["interval_seconds"]); ok {
		add(keyCheckInt, pluginsdk.TypeSensor, "", true, map[string]any{"unit": "s", "report_on_change": true})
	}
	if m.str("type") != "" {
		add(keyMonitorType, pluginsdk.TypeSensor, "", true,
			map[string]any{"value_labels": monitorTypeLabels(locale), "report_on_change": true})
	}
	return d
}

// instanceDevice is the device of the instance with the dashboard aggregates.
func instanceDevice(base, locale string) pluginsdk.Device {
	d := pluginsdk.Device{ExternalID: instanceID, Name: "UptimeSphere (" + hostOf(base) + ")", Manufacturer: manufacturer,
		Model: "UptimeSphere", Identifiers: []pluginsdk.Identifier{{Kind: "name", Value: "uptimesphere"}}}
	for _, k := range instanceSensors {
		attrs := map[string]any(nil)
		if k.key == "avg_response_time" {
			attrs = map[string]any{"unit": "ms"}
		}
		d.Capabilities = append(d.Capabilities, pluginsdk.Capability{ExternalID: capID(instanceID, k.key), Key: k.key,
			Name: text(locale, k.key), Type: pluginsdk.TypeSensor, Attributes: attrs})
	}
	d.Capabilities = append(d.Capabilities, pluginsdk.Capability{ExternalID: capID(instanceID, keyAnyDown), Key: keyAnyDown,
		Name: text(locale, keyAnyDown), Type: pluginsdk.TypeBinarySensor})
	return d
}

// signature identifies a device definition: a changed one is reported again.
func signature(d pluginsdk.Device) string {
	b, _ := json.Marshal(d)
	return string(b)
}

// sortedIDs returns the keys of a map in ascending order.
func sortedIDs[V any](m map[int]V) []int {
	ids := make([]int, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	return ids
}
