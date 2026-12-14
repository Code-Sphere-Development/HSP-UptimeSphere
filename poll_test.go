package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

const (
	m1 = "monitor-1"
	m2 = "monitor-2"
)

func cid(dev, key string) string { return dev + "-" + key }

func capsOf(d pluginsdk.Device) map[string]pluginsdk.Capability {
	out := map[string]pluginsdk.Capability{}
	for _, c := range d.Capabilities {
		out[c.Key] = c
	}
	return out
}

func TestFirstPollMapsMonitorsDashboardAndDetails(t *testing.T) {
	f := newFakeAPI(t)
	h, sink := newTestHandler(t, f, "de")
	h.round(context.Background(), h.sess)

	for _, id := range []string{instanceID, m1, m2} {
		if _, ok := sink.device(id); !ok {
			t.Fatalf("device %s not reported", id)
		}
	}

	// Monitor 1: https "Website".
	d, _ := sink.device(m1)
	if d.Name != "Website" || d.Model != "https" || d.Manufacturer != manufacturer {
		t.Fatalf("device: %+v", d)
	}
	caps := capsOf(d)
	for key, typ := range map[string]string{
		keyReachable: pluginsdk.TypeBinarySensor, keyStatus: pluginsdk.TypeSensor, keyStatusChange: pluginsdk.TypeEvent,
		keyLastChecked: pluginsdk.TypeSensor, keyNextCheck: pluginsdk.TypeSensor, keyResponseTime: pluginsdk.TypeSensor,
		"uptime_24h": pluginsdk.TypeSensor, "uptime_7d": pluginsdk.TypeSensor, "uptime_365d": pluginsdk.TypeSensor, keySSLDays: pluginsdk.TypeSensor,
	} {
		if c, ok := caps[key]; !ok || c.Type != typ {
			t.Errorf("capability %s: %+v", key, c)
		}
	}
	// Disabled by default: next check, the longer uptime windows, SSL days.
	for _, key := range []string{keyNextCheck, "uptime_7d", "uptime_30d", "uptime_90d", "uptime_365d", keySSLDays} {
		if !caps[key].Diagnostic {
			t.Errorf("%s should be created disabled", key)
		}
	}
	for _, key := range []string{keyReachable, keyStatus, keyStatusChange, keyLastChecked, keyResponseTime, "uptime_24h"} {
		if caps[key].Diagnostic {
			t.Errorf("%s should be enabled by default", key)
		}
	}
	if caps[keyLastChecked].DisplayHint != "timestamp" || caps[keyResponseTime].Attributes["unit"] != "ms" || caps["uptime_24h"].Attributes["unit"] != "%" {
		t.Errorf("display/units: %+v", caps)
	}
	attrs := caps[keyStatus].Attributes
	if attrs["target"] != "https://example.com" || attrs["location"] != "eu-central" || attrs["monitor_id"] != 1 || attrs["interval_seconds"] != 60 {
		t.Errorf("status attributes: %+v", attrs)
	}
	if tags, _ := attrs["tags"].([]string); len(tags) != 1 || tags[0] != "prod" {
		t.Errorf("tags: %+v", attrs["tags"])
	}
	// The raw config (headers!) is never exposed.
	if b, _ := json.Marshal(d); strings.Contains(string(b), "X-Secret") || strings.Contains(string(b), "abc") {
		t.Errorf("config leaked into the device: %s", b)
	}
	labels, _ := attrs["value_labels"].(map[string]string)
	if len(labels) != 7 || labels["down"] != "Nicht erreichbar" || labels["up"] != "Erreichbar" {
		t.Errorf("value_labels: %+v", labels)
	}
	if ev, _ := caps[keyStatusChange].Attributes["events"].([]string); strings.Join(ev, ",") != "down,up,warning,paused,maintenance" {
		t.Errorf("events: %+v", ev)
	}

	// Monitor 2: ping, no SSL sensor, no location.
	d2, _ := sink.device(m2)
	if _, ok := capsOf(d2)[keySSLDays]; ok {
		t.Error("ping monitor has an SSL sensor")
	}
	if _, ok := capsOf(d2)[keyStatus].Attributes["location"]; ok {
		t.Error("location reported for a monitor without one")
	}
	if capsOf(d2)[keyStatus].Attributes["target"] != "10.0.0.1" {
		t.Errorf("ping target: %v", capsOf(d2)[keyStatus].Attributes["target"])
	}

	// States of monitor 1.
	wantOn(t, sink, cid(m1, keyReachable), true)
	wantValue(t, sink, cid(m1, keyStatus), "up")
	wantValue(t, sink, cid(m1, keyLastChecked), "2026-09-14T10:00:00Z")
	wantValue(t, sink, cid(m1, keyNextCheck), "2026-09-14T10:01:00Z")
	wantValue(t, sink, cid(m1, keyResponseTime), 142)
	wantValue(t, sink, cid(m1, "uptime_24h"), 99.5)
	wantValue(t, sink, cid(m1, "uptime_7d"), 98.25)
	wantValue(t, sink, cid(m1, "uptime_30d"), 97.0)
	wantUnknown(t, sink, cid(m1, "uptime_90d")) // null: no results in that window
	wantUnknown(t, sink, cid(m1, "uptime_365d"))
	wantValue(t, sink, cid(m1, keySSLDays), 45)
	if c := reportedOf(t, sink, cid(m1, keySSLDays)); c.Reported.(map[string]any)["issuer"] != "Let's Encrypt" {
		t.Errorf("ssl details: %+v", c)
	}
	if c := reportedOf(t, sink, cid(m1, keyResponseTime)); c.Reported.(map[string]any)["http_code"] != 200 {
		t.Errorf("response time details: %+v", c)
	}
	// Monitor 2.
	wantOn(t, sink, cid(m2, keyReachable), false)
	wantValue(t, sink, cid(m2, keyStatus), "down")
	wantValue(t, sink, cid(m2, keyResponseTime), 12)
	// The event capability is available but has no value until a change.
	if c := reportedOf(t, sink, cid(m1, keyStatusChange)); c.Avail != pluginsdk.Available || c.Reported != nil {
		t.Errorf("event capability: %+v", c)
	}

	// Instance.
	wantValue(t, sink, cid(instanceID, "monitors_total"), 3)
	wantValue(t, sink, cid(instanceID, "monitors_online"), 1)
	wantValue(t, sink, cid(instanceID, "monitors_offline"), 1)
	wantValue(t, sink, cid(instanceID, "monitors_warning"), 1)
	wantValue(t, sink, cid(instanceID, "ssl_expiring_soon"), 0)
	wantValue(t, sink, cid(instanceID, "avg_response_time"), 200)
	wantOn(t, sink, cid(instanceID, keyAnyDown), true)
	id, _ := sink.device(instanceID)
	if !strings.HasPrefix(id.Name, "UptimeSphere (127.0.0.1:") {
		t.Errorf("instance name: %q", id.Name)
	}

	// Pagination: both pages once; only GET; the token only in the header.
	if f.count("/monitors?page=1") != 1 || f.count("/monitors?page=2") != 1 || f.count("/user") != 1 {
		t.Errorf("calls: %+v", f.allCalls())
	}
}

func TestEnglishNames(t *testing.T) {
	f := newFakeAPI(t)
	h, sink := newTestHandler(t, f, "en")
	h.round(context.Background(), h.sess)
	d, _ := sink.device(m1)
	caps := capsOf(d)
	if caps[keyStatusChange].Name != "Status change" || caps[keyReachable].Name != "Reachable" || caps["uptime_7d"].Name != "Uptime 7 days" {
		t.Errorf("names: %+v", caps)
	}
	if labels, _ := caps[keyStatus].Attributes["value_labels"].(map[string]string); labels["down"] != "Down" {
		t.Errorf("labels: %+v", labels)
	}
	i, _ := sink.device(instanceID)
	if capsOf(i)[keyAnyDown].Name != "Monitor down" {
		t.Errorf("instance: %+v", capsOf(i)[keyAnyDown])
	}
	h2, sink2 := newTestHandler(t, f, "")
	h2.round(context.Background(), h2.sess)
	d, _ = sink2.device(m1)
	if capsOf(d)[keyStatusChange].Name != "Statusänderung" {
		t.Errorf("default locale is German: %+v", capsOf(d)[keyStatusChange])
	}
	i, _ = sink2.device(instanceID)
	if capsOf(i)[keyAnyDown].Name != "Monitor ausgefallen" {
		t.Errorf("instance: %+v", capsOf(i)[keyAnyDown])
	}
}

// Paused, maintenance, pending and unknown say nothing about reachability:
// unknown, never a fake "off". A status the backend adds later is treated alike.
func TestReachabilityNeverFakeOff(t *testing.T) {
	for _, tc := range []struct {
		status string
		on     *bool
		value  string
	}{
		{"up", ptr(true), "up"}, {"warning", ptr(true), "warning"}, {"down", ptr(false), "down"},
		{"paused", nil, "paused"}, {"maintenance", nil, "maintenance"}, {"pending", nil, "pending"}, {"unknown", nil, "unknown"},
		{"flapping", nil, ""}, // not one of the seven: unknown reachability and status
	} {
		f := newFakeAPI(t)
		f.setStatusOf(0, tc.status)
		h, sink := newTestHandler(t, f, "de")
		h.round(context.Background(), h.sess)
		if tc.on == nil {
			wantUnknown(t, sink, cid(m1, keyReachable))
		} else {
			wantOn(t, sink, cid(m1, keyReachable), *tc.on)
		}
		if tc.value == "" {
			wantUnknown(t, sink, cid(m1, keyStatus))
		} else {
			wantValue(t, sink, cid(m1, keyStatus), tc.value)
		}
	}
}

func ptr[T any](v T) *T { return &v }

func TestInstanceWithoutDashboardFieldsIsUnknown(t *testing.T) {
	f := newFakeAPI(t)
	f.set("/dashboard", map[string]any{"total": 2, "offline": 0})
	h, sink := newTestHandler(t, f, "de")
	h.round(context.Background(), h.sess)
	wantValue(t, sink, cid(instanceID, "monitors_total"), 2)
	wantUnknown(t, sink, cid(instanceID, "avg_response_time"))
	wantOn(t, sink, cid(instanceID, keyAnyDown), false)
}

func TestNoHistoryMeansUnknownResponseTime(t *testing.T) {
	f := newFakeAPI(t)
	h := fixture(t, "history")
	h.(map[string]any)["data"].(map[string]any)["data"] = []any{}
	f.set("/monitors/1/history?limit=1", h)
	hd, sink := newTestHandler(t, f, "de")
	hd.round(context.Background(), hd.sess)
	wantUnknown(t, sink, cid(m1, keyResponseTime))
	wantUnknown(t, sink, cid(m1, keySSLDays))
	wantValue(t, sink, cid(m1, "uptime_24h"), 99.5)
}

func TestEventsAndSuppression(t *testing.T) {
	f := newFakeAPI(t)
	h, sink := newTestHandler(t, f, "de")
	ctx := context.Background()
	h.round(ctx, h.sess)
	// The baseline fires nothing, however the monitors start out.
	if c := reportedOf(t, sink, cid(m1, keyStatusChange)); c.Reported != nil {
		t.Fatalf("event at the baseline: %+v", c)
	}
	sink.take()

	fired := func(dev string) map[string]any {
		t.Helper()
		var last map[string]any
		for _, c := range sink.take() {
			if c.ExtID == cid(dev, keyStatusChange) && c.Reported != nil {
				last = c.Reported.(map[string]any)
			}
		}
		return last
	}

	// Unchanged: nothing.
	h.round(ctx, h.sess)
	if fired(m1) != nil {
		t.Fatal("event without a change")
	}

	// up -> down: one event named after the new status.
	f.setStatusOf(0, "down")
	h.round(ctx, h.sess)
	ev := fired(m1)
	if ev == nil || ev["event"] != "down" || ev["new_status"] != "down" || ev["old_status"] != "up" ||
		ev["monitor_id"] != 1 || ev["name"] != "Website" || ev["type"] != "https" || ev["last_checked_at"] != "2026-09-14T10:00:00Z" {
		t.Fatalf("event: %+v", ev)
	}
	seq1 := ev["seq"].(int64)

	// Not repeated while it stays down.
	h.round(ctx, h.sess)
	if fired(m1) != nil {
		t.Fatal("event repeated")
	}

	// down -> pending -> up: transitions into or out of pending are suppressed,
	// so the recovery through a retry cycle is not reported (as in the HA integration).
	f.setStatusOf(0, "pending")
	h.round(ctx, h.sess)
	f.setStatusOf(0, "up")
	h.round(ctx, h.sess)
	if fired(m1) != nil {
		t.Fatal("transient transition reported")
	}
	f.setStatusOf(0, "unknown")
	h.round(ctx, h.sess)
	f.setStatusOf(0, "down")
	h.round(ctx, h.sess)
	if fired(m1) != nil {
		t.Fatal("unknown -> down reported")
	}

	// down -> paused and paused -> maintenance fire; seq grows (same clock).
	f.setStatusOf(0, "paused")
	h.round(ctx, h.sess)
	ev = fired(m1)
	if ev == nil || ev["event"] != "paused" || ev["old_status"] != "down" || ev["seq"].(int64) <= seq1 {
		t.Fatalf("paused event: %+v (seq1 %d)", ev, seq1)
	}
	f.setStatusOf(0, "maintenance")
	h.round(ctx, h.sess)
	if ev = fired(m1); ev == nil || ev["event"] != "maintenance" || ev["old_status"] != "paused" {
		t.Fatalf("maintenance event: %+v", ev)
	}
	// Monitor 2 never changed.
	if fired(m2) != nil {
		t.Fatal("event for an unchanged monitor")
	}
}

// A restart (new handler) sets a new baseline: no burst of events, and the
// sequence number is clock based, so it does not restart at 1.
func TestSeqSurvivesRestart(t *testing.T) {
	f := newFakeAPI(t)
	h, sink := newTestHandler(t, f, "de")
	ctx := context.Background()
	h.round(ctx, h.sess)
	f.setStatusOf(0, "down")
	h.round(ctx, h.sess)
	c := reportedOf(t, sink, cid(m1, keyStatusChange))
	if c.Reported.(map[string]any)["seq"].(int64) != testNow.UnixMilli() {
		t.Fatalf("seq: %+v", c.Reported)
	}
	h2, sink2 := newTestHandler(t, f, "de")
	h2.round(ctx, h2.sess)
	for _, s := range sink2.take() {
		if s.ExtID == cid(m1, keyStatusChange) && s.Reported != nil {
			t.Fatalf("event after a restart: %+v", s)
		}
	}
}

func TestNewMonitorFiresNoEventAndGetsItsDetailAtOnce(t *testing.T) {
	f := newFakeAPI(t)
	h, sink := newTestHandler(t, f, "de")
	ctx := context.Background()
	h.round(ctx, h.sess)
	sink.take()
	before := f.count("/monitors/1/uptime")

	page2 := f.data["/monitors?page=2"]
	third := map[string]any{"id": float64(3), "name": "Mail", "type": "smtp", "status": "down",
		"config": map[string]any{"host": "mail.example.com", "port": float64(25)}, "tags": []any{}}
	monitorsPage(page2)
	page2.(map[string]any)["data"].(map[string]any)["data"] = append(monitorsPage(page2), third)
	f.set("/monitors?page=2", page2)
	f.set("/monitors/3/uptime", fixture(t, "uptime"))
	f.set("/monitors/3/history?limit=1", fixture(t, "history"))

	h.round(ctx, h.sess)
	d, ok := sink.device("monitor-3")
	if !ok || d.Name != "Mail" {
		t.Fatalf("new monitor not reported: %+v", d)
	}
	if capsOf(d)[keyStatus].Attributes["target"] != "mail.example.com:25" {
		t.Errorf("target: %v", capsOf(d)[keyStatus].Attributes["target"])
	}
	wantValue(t, sink, cid("monitor-3", "uptime_24h"), 99.5) // fetched at once, not after the detail interval
	for _, c := range sink.take() {
		if c.ExtID == cid("monitor-3", keyStatusChange) && c.Reported != nil {
			t.Fatalf("a new monitor has not changed: %+v", c)
		}
	}
	if f.count("/monitors/1/uptime") != before || f.count("/monitors/3/uptime") != 1 {
		t.Errorf("detail requests: monitor 1 %d (was %d), monitor 3 %d", f.count("/monitors/1/uptime"), before, f.count("/monitors/3/uptime"))
	}
}

// removeSecondPage makes the list end after page 1 (monitor 2 is gone).
func removeSecond(f *fakeAPI) {
	p := fixture(f.t, "monitors_page1")
	p.(map[string]any)["data"].(map[string]any)["meta"].(map[string]any)["last_page"] = float64(1)
	f.set("/monitors?page=1", p)
}

func restoreSecond(f *fakeAPI) { f.set("/monitors?page=1", fixture(f.t, "monitors_page1")) }

func TestWithdrawOnlyAfterTwoPollsWithoutIt(t *testing.T) {
	f := newFakeAPI(t)
	h, sink := newTestHandler(t, f, "de")
	ctx := context.Background()
	h.round(ctx, h.sess)

	removeSecond(f)
	h.round(ctx, h.sess)
	if len(sink.removed) != 0 {
		t.Fatalf("withdrawn after one poll: %v", sink.removed)
	}
	// Back for a poll: the counter starts over.
	restoreSecond(f)
	h.round(ctx, h.sess)
	removeSecond(f)
	h.round(ctx, h.sess)
	if len(sink.removed) != 0 {
		t.Fatalf("withdrawn without two consecutive misses: %v", sink.removed)
	}
	h.round(ctx, h.sess)
	if len(sink.removed) != 1 || sink.removed[0] != m2 {
		t.Fatalf("removed: %v", sink.removed)
	}
	// And it does not stay in the bookkeeping: no further removals.
	h.round(ctx, h.sess)
	if len(sink.removed) != 1 {
		t.Fatalf("removed again: %v", sink.removed)
	}
	// If it comes back it is reported as a new device, without an event.
	restoreSecond(f)
	n := sink.upserts(m2)
	sink.take()
	h.round(ctx, h.sess)
	if sink.upserts(m2) != n+1 {
		t.Error("returned monitor not reported again")
	}
	for _, c := range sink.take() {
		if c.ExtID == cid(m2, keyStatusChange) && c.Reported != nil {
			t.Fatalf("event for a returned monitor: %+v", c)
		}
	}
}

func TestDeviceChangeIsReportedAgain(t *testing.T) {
	f := newFakeAPI(t)
	h, sink := newTestHandler(t, f, "de")
	ctx := context.Background()
	h.round(ctx, h.sess)
	h.round(ctx, h.sess)
	if sink.upserts(m1) != 1 || sink.upserts(instanceID) != 1 {
		t.Fatalf("unchanged devices reported again: %d %d", sink.upserts(m1), sink.upserts(instanceID))
	}
	p := f.data["/monitors?page=1"]
	mon := monitorsPage(p)[0].(map[string]any)
	mon["name"], mon["tags"] = "Webseite", []any{map[string]any{"name": "prod"}, map[string]any{"name": "eu"}}
	f.set("/monitors?page=1", p)
	h.round(ctx, h.sess)
	d, _ := sink.device(m1)
	if sink.upserts(m1) != 2 || d.Name != "Webseite" {
		t.Fatalf("rename/tags not reported: %d %+v", sink.upserts(m1), d.Name)
	}
}

// Response time, uptime and SSL come on their own, slower interval.
func TestDetailIntervalIsSeparate(t *testing.T) {
	f := newFakeAPI(t)
	h, _ := newTestHandler(t, f, "de")
	ctx := context.Background()
	for range 4 {
		h.round(ctx, h.sess)
	}
	if n := f.count("/monitors?page=1"); n != 4 {
		t.Fatalf("polls: %d", n)
	}
	for _, id := range []string{"1", "2"} {
		if f.count("/monitors/"+id+"/uptime") != 1 || f.count("/monitors/"+id+"/history?limit=1") != 1 {
			t.Fatalf("detail of %s after four polls: uptime %d history %d", id,
				f.count("/monitors/"+id+"/uptime"), f.count("/monitors/"+id+"/history?limit=1"))
		}
	}
	h.detailRound(ctx, h.sess)
	if f.count("/monitors/1/uptime") != 2 || f.count("/monitors/2/uptime") != 2 || f.count("/monitors?page=1") != 4 {
		t.Fatal("a detail round must fetch details only")
	}
}

// The loop runs both intervals on their own timers.
func TestLoopRunsPollAndDetailOnTheirOwnTimers(t *testing.T) {
	f := newFakeAPI(t)
	sink := &fakeSink{}
	h := &handler{pollEvery: 10 * time.Millisecond, detailEvery: 250 * time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	raw, _ := json.Marshal(map[string]any{"base_url": f.srv.URL, "token": f.token})
	if err := h.start(ctx, sink, raw); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for f.count("/dashboard") < 20 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	polls, details := f.count("/dashboard"), f.count("/monitors/1/uptime")
	if polls < 20 || details < 1 || details*4 > polls {
		t.Fatalf("polls %d, detail fetches %d", polls, details)
	}
}

func TestOneFailingMonitorKeepsItsPreviousDetail(t *testing.T) {
	f := newFakeAPI(t)
	h, sink := newTestHandler(t, f, "de")
	ctx := context.Background()
	h.round(ctx, h.sess)
	wantValue(t, sink, cid(m2, "uptime_24h"), 99.5)

	up := fixture(t, "uptime")
	up.(map[string]any)["24h"] = 50.0
	f.set("/monitors/1/uptime", up)
	f.setStatus("/monitors/2/uptime", 500)
	h.detailRound(ctx, h.sess)
	wantValue(t, sink, cid(m1, "uptime_24h"), 50.0)
	wantValue(t, sink, cid(m2, "uptime_24h"), 99.5) // kept
	if strings.Contains(sink.logText(), "SECRET-BODY") {
		t.Fatal("response body logged")
	}
}

func TestAuthErrorIsClearAndMarksEverythingUnavailable(t *testing.T) {
	f := newFakeAPI(t)
	h, sink := newTestHandler(t, f, "de")
	ctx := context.Background()
	h.round(ctx, h.sess)
	f.mu.Lock()
	f.token = "another-token"
	f.mu.Unlock()
	h.round(ctx, h.sess)

	c := reportedOf(t, sink, cid(m1, keyStatus))
	if c.Avail != pluginsdk.Unavailable || c.Reason != "auth_failed" {
		t.Fatalf("state after a rejected token: %+v", c)
	}
	if c := reportedOf(t, sink, cid(instanceID, keyAnyDown)); c.Avail != pluginsdk.Unavailable {
		t.Fatalf("instance: %+v", c)
	}
	raw, err := h.Action(ctx, "status", nil)
	if err != nil {
		t.Fatal(err)
	}
	var st map[string]any
	_ = json.Unmarshal(raw, &st)
	if st["connected"] != false || !strings.Contains(st["last_error"].(string), "authentication failed") {
		t.Fatalf("status: %v", st)
	}
	if strings.Contains(string(raw)+sink.logText(), testToken) {
		t.Fatal("token in status or logs")
	}
	// The token is checked again on the next round; a fixed token recovers.
	f.mu.Lock()
	f.token = testToken
	f.mu.Unlock()
	users := f.count("/user")
	h.round(ctx, h.sess)
	if f.count("/user") != users+1 {
		t.Error("token not validated again")
	}
	wantValue(t, sink, cid(m1, keyStatus), "up")
	wantValue(t, sink, cid(m1, "uptime_24h"), 99.5)
}

func TestNoTeamIsClearAndNotAnAuthError(t *testing.T) {
	f := newFakeAPI(t)
	h, sink := newTestHandler(t, f, "de")
	ctx := context.Background()
	h.round(ctx, h.sess)

	// Another 403 is a plain HTTP error: the values stay for now.
	f.setStatus("/monitors?page=1", 403)
	h.round(ctx, h.sess)
	if c := reportedOf(t, sink, cid(m1, keyStatus)); c.Avail != pluginsdk.Available {
		t.Fatalf("a plain 403 must not mark unavailable at once: %+v", c)
	}
	// The team guard's 403 is told apart, at once, with its own reason.
	f.setStatus("/monitors?page=1", 403)
	f.setRaw("/monitors?page=1", `{"message":"You do not have access to any team for this application."}`)
	h.round(ctx, h.sess)
	if c := reportedOf(t, sink, cid(m1, keyStatus)); c.Avail != pluginsdk.Unavailable || c.Reason != "no_team" {
		t.Fatalf("no team: %+v", c)
	}
	raw, _ := h.Action(ctx, "status", nil)
	if !strings.Contains(string(raw), "no accessible team") {
		t.Fatalf("status: %s", raw)
	}
}

func TestThreeFailuresMakeUnavailableAndRecovery(t *testing.T) {
	f := newFakeAPI(t)
	h, sink := newTestHandler(t, f, "de")
	ctx := context.Background()
	h.round(ctx, h.sess)
	f.setStatus("/dashboard", 500)
	for i := 0; i < 2; i++ {
		h.round(ctx, h.sess)
		if c := reportedOf(t, sink, cid(m1, keyStatus)); c.Avail != pluginsdk.Available {
			t.Fatalf("unavailable after %d failures", i+1)
		}
	}
	h.round(ctx, h.sess)
	if c := reportedOf(t, sink, cid(m1, keyStatus)); c.Avail != pluginsdk.Unavailable || c.Reason != pluginsdk.ReasonNoResponse {
		t.Fatalf("after three failures: %+v", c)
	}
	f.clear("/dashboard")
	h.round(ctx, h.sess)
	wantValue(t, sink, cid(m1, keyStatus), "up")
	wantValue(t, sink, cid(m1, "uptime_24h"), 99.5)
	wantValue(t, sink, cid(instanceID, "monitors_total"), 3)
	if strings.Contains(sink.logText(), "SECRET-BODY") {
		t.Fatal("response body logged")
	}
}

func TestStateIsNotReportedAgainWhenUnchanged(t *testing.T) {
	f := newFakeAPI(t)
	h, sink := newTestHandler(t, f, "de")
	ctx := context.Background()
	h.round(ctx, h.sess)
	sink.take()
	h.round(ctx, h.sess)
	if st := sink.take(); len(st) != 0 {
		t.Fatalf("unchanged states reported again: %+v", st)
	}
}

func TestSingleValueCapabilities(t *testing.T) {
	f := newFakeAPI(t)
	h := fixture(t, "history")
	row := monitorsPage(h)[0].(map[string]any)
	row["error"] = "connection refused"
	f.set("/monitors/1/history?limit=1", h)
	hd, sink := newTestHandler(t, f, "de")
	hd.round(context.Background(), hd.sess)

	d, _ := sink.device(m1)
	caps := capsOf(d)
	for key, hint := range map[string]string{
		keyHTTPStatus: "", keyLastError: "", keySSLExpiresAt: "timestamp", keySSLIssuer: "",
		keyTarget: "", keyLocation: "", keyCheckInt: "", keyMonitorType: "",
	} {
		c, ok := caps[key]
		if !ok || c.Type != pluginsdk.TypeSensor || c.DisplayHint != hint || c.Name == "" {
			t.Errorf("capability %s: %+v", key, c)
		}
	}
	for _, key := range []string{keyHTTPStatus, keySSLIssuer, keyTarget, keyLocation, keyCheckInt, keyMonitorType} {
		if !caps[key].Diagnostic {
			t.Errorf("%s should be diagnostic", key)
		}
	}
	if caps[keyLastError].Diagnostic || caps[keySSLExpiresAt].Diagnostic {
		t.Error("last error and SSL expiry should be enabled by default")
	}
	if caps[keyCheckInt].Attributes["unit"] != "s" {
		t.Errorf("interval: %+v", caps[keyCheckInt])
	}
	if l, _ := caps[keyMonitorType].Attributes["value_labels"].(map[string]string); l["https"] != "HTTPS" || l["tcp"] != "TCP-Port" {
		t.Errorf("type labels: %+v", caps[keyMonitorType].Attributes)
	}
	// The existing keys and the status attributes stay.
	if caps[keyStatus].Attributes["target"] != "https://example.com" || caps[keySSLDays].Attributes["unit"] != "d" {
		t.Errorf("existing capabilities changed: %+v", caps)
	}

	wantValue(t, sink, cid(m1, keyHTTPStatus), 200)
	wantValue(t, sink, cid(m1, keyLastError), "connection refused")
	if c := reportedOf(t, sink, cid(m1, keyLastError)); c.Reported.(map[string]any)["problem"] != true {
		t.Errorf("last error without problem: %+v", c)
	}
	wantValue(t, sink, cid(m1, keySSLExpiresAt), "2026-10-29T10:00:00Z")
	wantValue(t, sink, cid(m1, keySSLIssuer), "Let's Encrypt")
	wantValue(t, sink, cid(m1, keyTarget), "https://example.com")
	wantValue(t, sink, cid(m1, keyLocation), "eu-central")
	wantValue(t, sink, cid(m1, keyCheckInt), 60)
	wantValue(t, sink, cid(m1, keyMonitorType), "https")
	// Still carried as attributes of the response time.
	if c := reportedOf(t, sink, cid(m1, keyResponseTime)); c.Reported.(map[string]any)["last_error"] != "connection refused" {
		t.Errorf("response time attributes: %+v", c)
	}

	// Monitor 2 (ping): no SSL, no HTTP status, no location; a clean check is an empty text.
	d2, _ := sink.device(m2)
	for _, key := range []string{keyHTTPStatus, keySSLExpiresAt, keySSLIssuer, keyLocation} {
		if _, ok := capsOf(d2)[key]; ok {
			t.Errorf("ping monitor has %s", key)
		}
	}
	wantValue(t, sink, cid(m2, keyTarget), "10.0.0.1")
	wantValue(t, sink, cid(m2, keyLastError), "")
	if c := reportedOf(t, sink, cid(m2, keyLastError)); c.Reported.(map[string]any)["problem"] != nil {
		t.Errorf("problem on a clean check: %+v", c)
	}
}

func TestSingleValuesUnknownWithoutData(t *testing.T) {
	f := newFakeAPI(t)
	h := fixture(t, "history")
	h.(map[string]any)["data"].(map[string]any)["data"] = []any{}
	f.set("/monitors/1/history?limit=1", h)
	hd, sink := newTestHandler(t, f, "de")
	hd.round(context.Background(), hd.sess)
	for _, key := range []string{keyHTTPStatus, keyLastError, keySSLExpiresAt, keySSLIssuer} {
		wantUnknown(t, sink, cid(m1, key))
	}
	wantValue(t, sink, cid(m1, keyTarget), "https://example.com")
}
