package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
)

const exampleV4 = `{"version":"4","groupKey":"private","truncatedAlerts":0,
"status":"firing","receiver":"private","externalURL":"https://private.invalid",
"groupLabels":{"private":"private"},"commonAnnotations":{"name":"private"},
"alerts":[{"status":"firing","labels":{"alertname":"private"},"generatorURL":"private"},
{"status":"resolved","annotations":{"label":"private"},"fingerprint":"private"}]}`

func TestProfiles(t *testing.T) {
	g, e1 := sourceProfile("grafana")
	m, e2 := sourceProfile("alertmanager")
	if e1 != nil || e2 != nil || g.directory != ".grafana-wxpusher" ||
		m.directory != ".alertmanager-wxpusher" || g.defaultPort != 9187 || m.defaultPort != 19187 ||
		g.path != "/grafana" || m.path != "/alertmanager" {
		t.Fatal("unexpected entry points")
	}
	for _, name := range []string{"", "../other", "ALERTMANAGER", "grafana "} {
		if _, err := sourceProfile(name); err == nil {
			t.Fatal("unknown source accepted")
		}
	}
}

func TestAlertmanagerWebhook(t *testing.T) {
	for _, tc := range []struct {
		name         string
		mode         profile
		target, body string
		code         int
		expected     string
	}{
		{"visible only", alertmanager, "/alertmanager", exampleV4, 204, wantText},
		{"truncated", alertmanager, "/alertmanager", `{"version":"4","status":"resolved","alerts":[{"status":"resolved"}],"truncatedAlerts":2}`, 204, "【磁盘】已截断 2 条，当前可见触发 0 条，恢复 1 条。"},
		{"wrong path", alertmanager, "/grafana", exampleV4, 404, ""},
		{"encoded path", alertmanager, "/%61lertmanager", exampleV4, 404, ""},
		{"empty query", alertmanager, "/alertmanager?", exampleV4, 404, ""},
		{"query", alertmanager, "/alertmanager?label=demo", exampleV4, 404, ""},
		{"grafana data", alertmanager, "/alertmanager", incoming, 400, ""},
		{"grafana endpoint", grafana, "/grafana", exampleV4, 400, ""},
		{"other source", grafana, "/alertmanager", exampleV4, 404, ""},
		{"empty group", alertmanager, "/alertmanager", `{"version":"4","status":"resolved","alerts":[],"truncatedAlerts":0}`, 400, ""},
		{"missing count", alertmanager, "/alertmanager", `{"version":"4","status":"firing","alerts":[{"status":"firing"}]}`, 400, ""},
		{"inconsistent status", alertmanager, "/alertmanager", `{"version":"4","status":"resolved","truncatedAlerts":0,"alerts":[{"status":"firing"}]}`, 400, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var preview bytes.Buffer
			a := adapter{profile: tc.mode, alias: "磁盘", bearer: "local", preview: &preview}
			attempt := func() {
				req := httptest.NewRequest("POST", tc.target, strings.NewReader(tc.body))
				req.Header.Set("Authorization", "Bearer local")
				req.Header.Set("Content-Type", "application/json")
				res := httptest.NewRecorder()
				a.ServeHTTP(res, req)
				if res.Code != tc.code || res.Body.Len() != 0 {
					t.Fatalf("unexpected response %d", res.Code)
				}
			}
			attempt()
			wantPreview := ""
			if tc.expected != "" {
				wantPreview = "本地预览 " + tc.expected + "\n"
			}
			if preview.String() != wantPreview {
				t.Fatal("unexpected preview")
			}
			calls := 0
			a.deliver = func(_ context.Context, s string) bool {
				if tc.expected == "" || s != tc.expected {
					t.Fatal("unexpected delivery")
				}
				calls++
				return true
			}
			attempt()
			if (tc.code == 204 && calls != 1) || (tc.code != 204 && calls != 0) || preview.String() != wantPreview {
				t.Fatal("delivery count or preview")
			}
		})
	}
}

func TestAllGroupOrders(t *testing.T) {
	for size := 1; size <= 8; size++ {
		for bits := 0; bits < (1 << size); bits++ {
			counts := 0
			values := make([]string, size)
			for i := range values {
				values[i] = `{"status":"resolved"}`
				if bits&(1<<i) != 0 {
					counts++
					values[i] = `{"status":"firing"}`
				}
			}
			overall := "firing"
			if counts == 0 {
				overall = "resolved"
			}
			for _, limit := range []int{0, 1, 3} {
				body := fmt.Sprintf(`{"version":"4","truncatedAlerts":%d,"alerts":[%s],"status":"%s"}`, limit, strings.Join(values, ","), overall)
				got, err := alertmanager.describe([]byte(body), "演练")
				want := fmt.Sprintf("【演练】触发 %d 条，恢复 %d 条。", counts, size-counts)
				if limit > 0 {
					want = fmt.Sprintf("【演练】已截断 %d 条，当前可见触发 %d 条，恢复 %d 条。", limit, counts, size-counts)
				} else if counts == 0 {
					want = fmt.Sprintf("【演练】本组恢复 %d 条。", size)
				}
				if err != nil || got != want {
					t.Fatalf("unexpected result for %d/%d/%d", size, bits, limit)
				}
			}
		}
	}
}
