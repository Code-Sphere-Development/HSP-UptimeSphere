package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
	"go.yaml.in/yaml/v3"
)

func TestParseConfig(t *testing.T) {
	c, err := parseConfig([]byte(`{"base_url":" https://up.example.org/ ","token":" abc "}`))
	want := config{BaseURL: "https://up.example.org", Token: "abc", VerifyTLS: true, PollSeconds: 60, DetailMinutes: 30}
	if err != nil || c != want {
		t.Fatalf("defaults: %+v %v", c, err)
	}
	// Like the HA config flow: scheme optional (https), path and /api/v1 dropped.
	for in, base := range map[string]string{
		"up.example.org":                    "https://up.example.org",
		"http://10.0.0.5:8080/app":          "http://10.0.0.5:8080",
		"https://up.example.org/api/v1":     "https://up.example.org",
		"https://up.example.org/x?a=b#frag": "https://up.example.org",
		"HTTPS://Up.Example.org:8443/":      "https://Up.Example.org:8443",
	} {
		raw, _ := json.Marshal(map[string]any{"base_url": in, "token": "x"})
		if c, err := parseConfig(raw); err != nil || c.BaseURL != base {
			t.Errorf("%q: %q %v", in, c.BaseURL, err)
		}
	}
	c, err = parseConfig([]byte(`{"base_url":"https://x","token":"x","verify_tls":false,"poll_seconds":30,"detail_minutes":360}`))
	if err != nil || c.VerifyTLS || c.PollSeconds != 30 || c.DetailMinutes != 360 {
		t.Fatalf("explicit: %+v %v", c, err)
	}
	if c.pollEvery() != 30*time.Second || c.detailEvery() != 6*time.Hour {
		t.Fatalf("durations: %v %v", c.pollEvery(), c.detailEvery())
	}
	bad := []string{
		``, `{}`, `[]`, `{"base_url":"https://x"}`, `{"token":"x"}`,
		`{"base_url":"ftp://x","token":"x"}`, `{"base_url":"file:///etc/passwd","token":"x"}`,
		`{"base_url":"javascript:alert(1)","token":"x"}`, `{"base_url":"//x","token":"x"}`, `{"base_url":"https://","token":"x"}`,
		`{"base_url":"https://u:p@x","token":"x"}`, `{"base_url":"  ","token":"x"}`,
		`{"base_url":"https://x","token":"x","poll_seconds":29}`, `{"base_url":"https://x","token":"x","poll_seconds":3601}`,
		`{"base_url":"https://x","token":"x","detail_minutes":4}`, `{"base_url":"https://x","token":"x","detail_minutes":361}`,
	}
	for _, in := range bad {
		if _, err := parseConfig([]byte(in)); err == nil {
			t.Errorf("accepted %q", in)
		} else if strings.Contains(err.Error(), `"x"`) || strings.Contains(err.Error(), "u:p") {
			t.Errorf("error repeats the config: %v", err)
		}
	}
}

func TestNames(t *testing.T) {
	for _, tc := range []struct{ in, key, want string }{
		{"", "status_change", "Statusänderung"}, {"de", "reachable", "Erreichbar"}, {"de-DE", "any_monitor_down", "Monitor ausgefallen"},
		{"en", "status_change", "Status change"}, {"EN_us", "any_monitor_down", "Monitor down"}, {"fr", "last_checked", "Letzte Prüfung"},
		{"en", "ssl_expiry_days", "SSL certificate expires in"}, {"de", "uptime_90d", "Uptime 90 Tage"},
	} {
		if got := text(tc.in, tc.key); got != tc.want {
			t.Errorf("text(%q,%q) = %q, want %q", tc.in, tc.key, got, tc.want)
		}
	}
	keys := func(m map[string]string) []string {
		var out []string
		for k := range m {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}
	if !reflect.DeepEqual(keys(textDE), keys(textEN)) || !reflect.DeepEqual(keys(statusLabelsDE), keys(statusLabelsEN)) {
		t.Fatal("de and en names differ")
	}
	// Every capability the plugin creates has a name in both languages, and
	// both languages label all seven states.
	for _, loc := range []string{"de", "en"} {
		lab := statusLabels(loc)
		for _, s := range monitorStatuses {
			if lab[s] == "" {
				t.Errorf("%s: no label for %s", loc, s)
			}
		}
		if len(lab) != 7 {
			t.Errorf("%s: %d labels", loc, len(lab))
		}
	}
	for _, k := range []string{keyReachable, keyStatus, keyStatusChange, keyLastChecked, keyNextCheck, keyResponseTime, keySSLDays, keyAnyDown} {
		if textDE[k] == "" || textEN[k] == "" {
			t.Errorf("no name for %s", k)
		}
	}
	for _, p := range uptimePeriods {
		if textDE[uptimeKey(p)] == "" || textEN[uptimeKey(p)] == "" {
			t.Errorf("no name for uptime %s", p)
		}
	}
	for _, k := range instanceSensors {
		if textDE[k.key] == "" || textEN[k.key] == "" {
			t.Errorf("no name for %s", k.key)
		}
	}
}

func TestSevenStates(t *testing.T) {
	if len(monitorStatuses) != 7 {
		t.Fatalf("%v", monitorStatuses)
	}
	for _, s := range []string{"unknown", "pending", "up", "down", "warning", "paused", "maintenance"} {
		if !knownStatus(s) {
			t.Errorf("%s not known", s)
		}
	}
	if knownStatus("flapping") || knownStatus("") {
		t.Error("unknown status accepted")
	}
}

func TestTarget(t *testing.T) {
	for _, tc := range []struct {
		m    monitor
		want string
	}{
		{monitor{"type": "https", "config": map[string]any{"url": "https://example.com", "headers": map[string]any{"X-Secret": "abc"}}}, "https://example.com"},
		{monitor{"type": "http", "config": map[string]any{"url": "http://u:pw@example.com/x"}}, "http://example.com/x"},
		{monitor{"type": "ping", "config": map[string]any{"host": "10.0.0.1"}}, "10.0.0.1"},
		{monitor{"type": "tcp", "config": map[string]any{"host": "h", "port": float64(22)}}, "h:22"},
		{monitor{"type": "postgresql", "config": map[string]any{"host": "db", "port": float64(5432), "password": "x"}}, "db:5432"},
		{monitor{"type": "dns", "config": map[string]any{"host": "example.com"}}, "example.com"},
		{monitor{"type": "docker_container", "config": map[string]any{"host": "unix", "port": float64(1)}}, "unix"},
		{monitor{"type": "heartbeat", "config": map[string]any{}}, ""},
		{monitor{"type": "tcp"}, ""},
		{monitor{"type": "tcp", "config": "x"}, ""},
	} {
		if got := tc.m.target(); got != tc.want {
			t.Errorf("%v: %q, want %q", tc.m, got, tc.want)
		}
	}
	if tags := (monitor{"tags": []any{map[string]any{"name": "a"}, "junk", map[string]any{"id": 1}, map[string]any{"name": "b"}}}).tags(); !reflect.DeepEqual(tags, []string{"a", "b"}) {
		t.Errorf("tags: %v", tags)
	}
}

func TestNumbersAndTimestamps(t *testing.T) {
	if v, ok := asInt(float64(3)); !ok || v != 3 {
		t.Error("asInt")
	}
	for _, bad := range []any{nil, true, "3", []any{}} {
		if _, ok := asInt(bad); ok {
			t.Errorf("asInt(%v) accepted", bad)
		}
		if _, ok := asFloat(bad); ok {
			t.Errorf("asFloat(%v) accepted", bad)
		}
	}
	if ts, ok := timestamp("2026-09-14T10:00:00.000000Z"); !ok || ts != "2026-09-14T10:00:00Z" {
		t.Errorf("timestamp: %q %v", ts, ok)
	}
	if ts, ok := timestamp("2026-10-29T10:00:00+02:00"); !ok || ts != "2026-10-29T08:00:00Z" {
		t.Errorf("timestamp with zone: %q %v", ts, ok)
	}
	for _, bad := range []any{nil, "", "gestern", 5.0} {
		if _, ok := timestamp(bad); ok {
			t.Errorf("timestamp(%v) accepted", bad)
		}
	}
}

// Neither the token nor a response body reaches an error, a log line, a
// status or a reported value.
func TestNoSecretsInErrorsLogsOrValues(t *testing.T) {
	f := newFakeAPI(t)
	h, sink := newTestHandler(t, f, "de")
	ctx := context.Background()
	h.round(ctx, h.sess)
	f.setStatus("/dashboard", 500)
	f.setRaw("/monitors/1/history?limit=1", "{broken SECRET-BODY")
	h.round(ctx, h.sess)
	h.round(ctx, h.sess)
	h.detailRound(ctx, h.sess)

	_, err := h.sess.cl.monitors(ctx)
	_, err2 := h.sess.cl.latestResult(ctx, 1)
	for _, e := range []error{err, err2} {
		if e != nil && (strings.Contains(e.Error(), "SECRET-BODY") || strings.Contains(e.Error(), testToken)) {
			t.Fatalf("error: %v", e)
		}
	}
	if err2 == nil {
		t.Fatal("broken history accepted")
	}
	raw, _ := h.Action(ctx, "status", nil)
	all := string(raw) + sink.logText()
	for _, s := range sink.states {
		b, _ := json.Marshal(s)
		all += string(b)
	}
	for _, d := range sink.devices {
		b, _ := json.Marshal(d)
		all += string(b)
	}
	if !strings.Contains(sink.logText(), "warn") || strings.Contains(all, "SECRET-BODY") || strings.Contains(all, testToken) {
		t.Fatalf("logs/status/values:\n%s", sink.logText())
	}
	// A transport error does not repeat the URL.
	f.srv.Close()
	_, err = h.sess.cl.dashboard(ctx)
	if err == nil || strings.Contains(err.Error(), "/api/v1") || strings.Contains(err.Error(), testToken) {
		t.Fatalf("transport error: %v", err)
	}
}

func TestOnlyGETRequests(t *testing.T) {
	f := newFakeAPI(t)
	h, _ := newTestHandler(t, f, "de")
	ctx := context.Background()
	h.round(ctx, h.sess)
	h.detailRound(ctx, h.sess)
	for _, c := range f.allCalls() {
		if c.Method != http.MethodGet {
			t.Errorf("%s %s", c.Method, c.Path)
		}
		if c.Auth != "Bearer "+testToken {
			t.Errorf("auth on %s: %q", c.Path, c.Auth)
		}
	}
	if len(f.allCalls()) == 0 {
		t.Fatal("no calls")
	}
}

func TestResponseLimit(t *testing.T) {
	f := newFakeAPI(t)
	h, sink := newTestHandler(t, f, "de")
	f.setRaw("/dashboard", `{"total":1,"pad":"`+strings.Repeat("x", maxResponse)+`"}`)
	if _, err := h.sess.cl.dashboard(context.Background()); err != errTooLarge {
		t.Fatalf("oversized reply: %v", err)
	}
	h.round(context.Background(), h.sess)
	if len(sink.devices) != 0 {
		t.Fatal("an oversized reply must not produce devices")
	}
}

func TestRedirectNotFollowed(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("redirect followed with auth %q", r.Header.Get("Authorization"))
	}))
	defer other.Close()
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusFound)
	}))
	defer redir.Close()
	cl := newClient(redir.URL, testToken, true)
	err := cl.user(context.Background())
	if err == nil {
		t.Fatal("redirect accepted")
	}
	if se, ok := err.(*statusError); !ok || se.code != http.StatusFound {
		t.Fatalf("error: %v", err)
	}
}

func TestEnvelopeAndReplyValidation(t *testing.T) {
	ctx := context.Background()
	f := newFakeAPI(t)
	cl := newClient(f.srv.URL, testToken, true)

	// A login page of a reverse proxy, a list, null and an empty body are not the API.
	for _, body := range []string{"<html>login</html>", "[]", "null", "  ", `"text"`} {
		f.setRaw("/dashboard", body)
		if _, err := cl.dashboard(ctx); err != errInvalidReply {
			t.Errorf("%q: %v", body, err)
		}
	}
	// List endpoints are double wrapped; anything else is invalid.
	for _, body := range []string{`{"data":[]}`, `{"data":{"data":{}}}`, `{}`, `{"data":{"meta":{}}}`} {
		f.setRaw("/monitors?page=1", body)
		if _, err := cl.monitors(ctx); err != errInvalidReply {
			t.Errorf("%q: %v", body, err)
		}
	}
	// No usable meta: a short page ends the walk; a full page asks for the next.
	f.clear("/monitors?page=1")
	f.set("/monitors?page=1", map[string]any{"data": map[string]any{"data": []any{map[string]any{"id": 1}, "junk"}}})
	got, err := cl.monitors(ctx)
	if err != nil || len(got) != 1 || f.count("/monitors?page=2") != 0 {
		t.Fatalf("short page: %v %v", got, err)
	}
	full := make([]any, monitorsPageSize)
	for i := range full {
		full[i] = map[string]any{"id": float64(i + 1)}
	}
	f.set("/monitors?page=1", map[string]any{"data": map[string]any{"data": full}})
	f.set("/monitors?page=2", map[string]any{"data": map[string]any{"data": []any{map[string]any{"id": float64(99)}}}})
	if got, err = cl.monitors(ctx); err != nil || len(got) != monitorsPageSize+1 {
		t.Fatalf("two pages: %d %v", len(got), err)
	}
	// A server that keeps advertising pages is stopped.
	f2 := newFakeAPI(t)
	endless := map[string]any{"data": map[string]any{"data": []any{map[string]any{"id": 1}}, "meta": map[string]any{"last_page": float64(1000)}}}
	for p := 1; p <= maxPages+1; p++ {
		f2.set("/monitors?page="+itoa(p), endless)
	}
	if _, err := newClient(f2.srv.URL, testToken, true).monitors(ctx); err != nil {
		t.Fatal(err)
	}
	if f2.count("/monitors?page=101") != 0 {
		t.Fatal("pagination not bounded")
	}
}

func itoa(i int) string { b, _ := json.Marshal(i); return string(b) }

func TestStatusErrors(t *testing.T) {
	ctx := context.Background()
	f := newFakeAPI(t)
	cl := newClient(f.srv.URL, "wrong", true)
	if err := cl.user(ctx); err != errAuth {
		t.Fatalf("401: %v", err)
	}
	cl = newClient(f.srv.URL, testToken, true)
	for code, want := range map[int]string{404: "HTTP 404", 500: "HTTP 500", 403: "HTTP 403"} {
		f.setStatus("/user", code)
		err := cl.user(ctx)
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "SECRET-BODY") {
			t.Errorf("%d: %v", code, err)
		}
	}
	f.setStatus("/user", 403)
	f.setRaw("/user", `{"message":"You do not have access to any team for this application."}`)
	if err := cl.user(ctx); err != errNoTeam {
		t.Fatalf("no team: %v", err)
	}
}

func TestVerifyTLS(t *testing.T) {
	f := newFakeAPIUnstarted(t)
	f.srv = httptest.NewTLSServer(http.HandlerFunc(f.serve))
	defer f.srv.Close()
	if err := newClient(f.srv.URL, testToken, true).user(context.Background()); err == nil {
		t.Fatal("a self-signed certificate was accepted with verify_tls on")
	}
	if err := newClient(f.srv.URL, testToken, false).user(context.Background()); err != nil {
		t.Fatalf("verify_tls off: %v", err)
	}
}

func TestRequestDeadline(t *testing.T) {
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-block:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(block)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := newClient(srv.URL, testToken, true).user(ctx); err == nil || time.Since(start) > 5*time.Second {
		t.Fatalf("no deadline: %v after %v", err, time.Since(start))
	}
	if newClient("http://x", "t", true).http.Timeout != requestTimeout || requestTimeout > 30*time.Second {
		t.Fatal("client without its own timeout")
	}
}

func TestConfigChanged(t *testing.T) {
	f := newFakeAPI(t)
	h, sink := newTestHandler(t, f, "de")
	first := h.sess
	raw, _ := json.Marshal(map[string]any{"base_url": f.srv.URL, "token": f.token})
	if err := h.ConfigChanged(context.Background(), raw); err != nil || h.sess != first {
		t.Fatalf("same config restarted polling: %v", err)
	}
	raw, _ = json.Marshal(map[string]any{"base_url": f.srv.URL, "token": f.token, "poll_seconds": 120})
	if err := h.ConfigChanged(context.Background(), raw); err != nil || h.sess == first || h.cfg.PollSeconds != 120 {
		t.Fatalf("new config: %v", err)
	}
	// An invalid config is an error and stops polling; everything is unavailable.
	h.round(context.Background(), h.sess)
	if err := h.ConfigChanged(context.Background(), []byte(`{"base_url":"https://x"}`)); err == nil || strings.Contains(err.Error(), f.token) {
		t.Fatalf("invalid config: %v", err)
	}
	if c := reportedOf(t, sink, cid(m1, keyStatus)); c.Reason != "not_configured" {
		t.Fatalf("after unconfigure: %+v", c)
	}
	if ok := h.requestRefresh(); ok {
		t.Error("refresh while not configured")
	}
	var pe *pluginsdk.Error
	if _, err := h.Action(context.Background(), "nope", nil); !errors.As(err, &pe) || pe.Code != "unknown_action" {
		t.Errorf("unknown action: %v", err)
	}
}

func TestStartWithoutConfigurationCallsNothing(t *testing.T) {
	sink := &fakeSink{}
	h := &handler{manual: true}
	if err := h.start(context.Background(), sink, nil); err != nil {
		t.Fatal(err)
	}
	if h.configured || len(sink.devices) != 0 || !strings.Contains(sink.logText(), "not configured") {
		t.Fatalf("%+v %s", h.configured, sink.logText())
	}
	raw, _ := h.Action(context.Background(), "status", nil)
	if !strings.Contains(string(raw), `"configured":false`) {
		t.Fatalf("status: %s", raw)
	}
}

func TestPluginFiles(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("plugin", "plugin.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		ID         string            `yaml:"id"`
		Name       map[string]string `yaml:"name"`
		Version    string            `yaml:"version"`
		Protocol   int               `yaml:"protocol"`
		Provides   []string          `yaml:"provides"`
		Executable string            `yaml:"executable"`
		UI         struct {
			Actions []struct{ ID, Min string } `yaml:"actions"`
		} `yaml:"ui"`
	}
	if err := yaml.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if m.ID != "uptimesphere" || m.Version != "0.1.0" || m.Protocol != 1 || m.Executable != "plugin-uptimesphere" ||
		m.Name["de"] != "UptimeSphere" || m.Name["en"] != "UptimeSphere" || len(m.Provides) != 0 {
		t.Fatalf("manifest: %+v", m)
	}
	for _, a := range m.UI.Actions {
		if a.Min != "admin" {
			t.Errorf("action %s is not admin-only", a.ID)
		}
	}

	var schema struct {
		Required   []string                  `json:"required"`
		Properties map[string]map[string]any `json:"properties"`
	}
	b, _ := os.ReadFile(filepath.Join("plugin", "schema.json"))
	if err := json.Unmarshal(b, &schema); err != nil {
		t.Fatal(err)
	}
	p := schema.Properties
	if !reflect.DeepEqual(schema.Required, []string{"base_url", "token"}) || p["token"]["format"] != "password" ||
		p["verify_tls"]["type"] != "boolean" || p["verify_tls"]["default"] != true ||
		p["poll_seconds"]["minimum"] != float64(30) || p["poll_seconds"]["maximum"] != float64(3600) || p["poll_seconds"]["default"] != float64(60) ||
		p["detail_minutes"]["minimum"] != float64(5) || p["detail_minutes"]["maximum"] != float64(360) || p["detail_minutes"]["default"] != float64(30) {
		t.Fatalf("schema: %+v", schema)
	}
	if len(p) != 5 {
		t.Errorf("properties: %v", p)
	}
	for _, lang := range []string{"de", "en"} {
		var tx map[string]string
		b, _ := os.ReadFile(filepath.Join("plugin", "i18n", lang+".json"))
		if err := json.Unmarshal(b, &tx); err != nil {
			t.Fatal(err)
		}
		for name, prop := range p {
			if tx[prop["title"].(string)] == "" {
				t.Errorf("%s: no text for %s", lang, name)
			}
		}
	}
}
