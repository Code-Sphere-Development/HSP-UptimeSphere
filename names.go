package main

import "strings"

// defaultLocale is used when the core sends no or an unknown language.
const defaultLocale = "de"

// normalizeLocale reduces the system language sent by the core ("de", "en",
// perhaps "de-DE") to a supported one; anything else becomes "de".
func normalizeLocale(locale string) string {
	l := strings.ToLower(strings.TrimSpace(locale))
	if i := strings.IndexAny(l, "-_"); i > 0 {
		l = l[:i]
	}
	if l == "de" || l == "en" {
		return l
	}
	return defaultLocale
}

var textDE = map[string]string{
	"reachable": "Erreichbar", "status": "Status", "status_change": "Statusänderung",
	"last_checked": "Letzte Prüfung", "next_check": "Nächste Prüfung", "response_time": "Antwortzeit",
	"uptime_24h": "Uptime 24 h", "uptime_7d": "Uptime 7 Tage", "uptime_30d": "Uptime 30 Tage",
	"uptime_90d": "Uptime 90 Tage", "uptime_365d": "Uptime 365 Tage",
	"ssl_expiry_days":  "SSL-Zertifikat läuft ab in",
	"monitors_total":   "Monitore gesamt",
	"monitors_online":  "Monitore online",
	"monitors_offline": "Monitore offline", "monitors_warning": "Monitore mit Warnung",
	"ssl_expiring_soon": "SSL läuft bald ab", "avg_response_time": "Mittlere Antwortzeit",
	"any_monitor_down": "Monitor ausgefallen",
	"monitor":          "Monitor",
}

var textEN = map[string]string{
	"reachable": "Reachable", "status": "Status", "status_change": "Status change",
	"last_checked": "Last checked", "next_check": "Next check", "response_time": "Response time",
	"uptime_24h": "Uptime 24 h", "uptime_7d": "Uptime 7 days", "uptime_30d": "Uptime 30 days",
	"uptime_90d": "Uptime 90 days", "uptime_365d": "Uptime 365 days",
	"ssl_expiry_days":  "SSL certificate expires in",
	"monitors_total":   "Monitors total",
	"monitors_online":  "Monitors online",
	"monitors_offline": "Monitors offline", "monitors_warning": "Monitors warning",
	"ssl_expiring_soon": "SSL expiring soon", "avg_response_time": "Average response time",
	"any_monitor_down": "Monitor down",
	"monitor":          "Monitor",
}

// statusLabelsDE and statusLabelsEN are the display texts of the seven
// states of a monitor (value_labels of the status sensor). The raw values
// stay English: states and automations use them.
var statusLabelsDE = map[string]string{
	"unknown": "Unbekannt", "pending": "Ausstehend", "up": "Erreichbar", "down": "Nicht erreichbar",
	"warning": "Warnung", "paused": "Pausiert", "maintenance": "Wartung",
}

var statusLabelsEN = map[string]string{
	"unknown": "Unknown", "pending": "Pending", "up": "Up", "down": "Down",
	"warning": "Warning", "paused": "Paused", "maintenance": "Maintenance",
}

// text returns the name with the given key in the locale (normalized here).
func text(locale, key string) string {
	if normalizeLocale(locale) == "en" {
		return textEN[key]
	}
	return textDE[key]
}

// statusLabels returns a copy of the status texts in the locale.
func statusLabels(locale string) map[string]string {
	src := statusLabelsDE
	if normalizeLocale(locale) == "en" {
		src = statusLabelsEN
	}
	out := make(map[string]string, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}
