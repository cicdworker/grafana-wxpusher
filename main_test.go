package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"text/template"
)

func TestOfflineExamples(t *testing.T) {
	want := []string{
		"【演练】触发 3 条，恢复 0 条。",
		"【演练】触发 1 条，恢复 2 条。",
		"【演练】本组恢复 1 条。",
		"【演练】已截断 2 条，当前可见触发 0 条，恢复 1 条。",
	}
	if len(samples) != len(want) {
		t.Fatal("example count")
	}
	for i, s := range samples {
		got, err := grafana.describe([]byte(s), "演练")
		if err != nil || got != want[i] {
			t.Fatalf("sample %d: %s", i, got)
		}
	}
}

func TestInvalid(t *testing.T) {
	for _, s := range []string{
		"", "null", samples[1] + samples[1],
		`{"version":"1","status":"resolved","truncatedAlerts":0,"alerts":[]}`,
		`{"version":"1","status":"resolved","alerts":[{"status":"resolved"}]}`,
		`{"version":"1","status":"resolved","truncatedAlerts":-1,"alerts":[{"status":"resolved"}]}`,
		`{"version":"1","status":"resolved","truncatedAlerts":null,"alerts":[{"status":"resolved"}]}`,
		`{"version":"1","status":"resolved","truncatedAlerts":0,"alerts":[{"status":"firing"}]}`,
		`{"version":"1","status":"firing","truncatedAlerts":0,"alerts":[{"status":"resolved"}]}`,
		`{"version":"1","status":"firing","truncatedAlerts":0,"alerts":[{"status":"pending"}]}`,
		`{"version":"4","status":"firing","truncatedAlerts":0,"alerts":[{"status":"firing"}]}`,
	} {
		if _, err := grafana.describe([]byte(s), "Grafana"); err == nil {
			t.Fatalf("accepted: %q", s)
		}
	}
	for _, v := range []string{"", "SPT_demo", "x\ny", "https://demo.invalid", strings.Repeat("云", 17)} {
		if _, err := grafana.describe([]byte(samples[0]), v); err == nil {
			t.Fatal("invalid alias accepted")
		}
	}
}

type webhookAlert struct{ Status, Notes string }
type webhookAlerts []webhookAlert

func (a webhookAlerts) Firing() webhookAlerts {
	var result webhookAlerts
	for _, v := range a {
		if v.Status == "firing" {
			result = append(result, v)
		}
	}
	return result
}

func TestGrafanaTemplate(t *testing.T) {
	tmpl := template.Must(template.ParseFiles("minimal.tmpl"))
	for i, s := range samples {
		var data struct {
			Alerts          webhookAlerts
			TruncatedAlerts *int
		}
		if err := json.Unmarshal([]byte(s), &data); err != nil {
			t.Fatal(err)
		}
		data.Alerts[0].Notes = "private"
		var b bytes.Buffer
		if err := tmpl.Execute(&b, data); err != nil {
			t.Fatal(err)
		}
		got, err := grafana.describe(b.Bytes(), "演练")
		want, _ := grafana.describe([]byte(s), "演练")
		if err != nil || strings.Contains(b.String(), "private") || got != want {
			t.Fatalf("template %d", i)
		}
	}
}

type mockTransport func(*http.Request) (*http.Response, error)

func (f mockTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

const synthetic = "SPT_" + "dummy"
const accepted = `{"code":1000,"success":true,"data":[{"code":1000}]}`

func TestResults(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		ok     bool
	}{
		{"ok", 200, accepted, true},
		{"no-success", 200, `{"code":1000,"data":[{"code":1000}]}`, true},
		{"top-code", 200, `{"code":1001,"data":[{"code":1000}]}`, false},
		{"top-false", 200, `{"code":1000,"success":false,"data":[{"code":1000}]}`, false},
		{"top-null", 200, `{"code":1000,"success":null,"data":[{"code":1000}]}`, false},
		{"recipient-false", 200, `{"code":1000,"data":[{"code":1000,"success":false}]}`, false},
		{"recipient-error", 200, `{"code":1000,"data":[{"code":1001}]}`, false},
		{"recipient-type", 200, `{"code":1000,"data":[{"code":"1000"}]}`, false},
		{"empty", 200, `{"code":1000,"data":[]}`, false},
		{"extra", 200, `{"code":1000,"data":[{"code":1000},{"code":1000}]}`, false},
		{"oversized", 200, accepted + strings.Repeat(" ", maxReply), false},
		{"invalid-json", 200, "{", false},
		{"redirect", 307, accepted, false},
		{"http-error", 503, accepted, false},
		{"disconnect", 0, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			c := client()
			c.Transport = mockTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if calls != 1 || r.Method != "POST" || r.URL.String() != endpoint || r.Header.Get("Authorization") != "" {
					t.Fatal("unexpected or redirected request")
				}
				if tc.status == 0 {
					return nil, fmt.Errorf("synthetic transport failure")
				}
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body)), Header: http.Header{"Location": {"https://elsewhere.invalid/"}}}, nil
			})
			if push(context.Background(), c, synthetic, "demo") != tc.ok || calls != 1 {
				t.Fatal("unexpected result")
			}
		})
	}
}

const incoming = `{"version":"1","truncatedAlerts":0,"status":"firing","title":"private","externalURL":"https://private.invalid","message":"private","alerts":[{"status":"firing","labels":{"foo":"private"},"annotations":{"secret":"private"}},{"status":"resolved"}]}`
const wantText = "【磁盘】触发 1 条，恢复 1 条。"

func exercise(a adapter, body string, edit func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/grafana", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Authorization", "Bearer "+a.bearer)
	if edit != nil {
		edit(req)
	}
	rec := httptest.NewRecorder()
	a.ServeHTTP(rec, req)
	return rec
}

func TestPreviewAndSend(t *testing.T) {
	var b bytes.Buffer
	a := adapter{profile: grafana, alias: "磁盘", bearer: "sample-local", preview: &b}
	out := exercise(a, incoming, nil)
	if out.Code != 204 || b.String() != "本地预览 "+wantText+"\n" || out.Body.Len() != 0 {
		t.Fatal("bad preview")
	}
	b.Reset()
	c := client()
	calls := 0
	c.Transport = mockTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		got, err := io.ReadAll(r.Body)
		expected, _ := json.Marshal(map[string]any{"content": wantText, "contentType": 1, "spt": synthetic})
		if err != nil || !bytes.Equal(got, expected) || r.Header.Get("Content-Type") != "application/json; charset=utf-8" || r.Header.Get("Authorization") != "" {
			t.Fatal("unexpected fields sent")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(accepted))}, nil
	})
	a.deliver = func(ctx context.Context, text string) bool { return push(ctx, c, synthetic, text) }
	if exercise(a, incoming, nil).Code != 204 || b.Len() != 0 || calls != 1 {
		t.Fatal("send mismatch")
	}
	a.deliver = func(context.Context, string) bool { return false }
	if exercise(a, incoming, nil).Code != 502 || b.Len() != 0 {
		t.Fatal("did not propagate failure")
	}
}

func TestRequestGuards(t *testing.T) {
	a := adapter{profile: grafana, alias: "磁盘", bearer: "local", deliver: func(context.Context, string) bool { t.Fatal("unexpected send"); return false }}
	for _, tc := range []struct {
		name string
		body string
		edit func(*http.Request)
		code int
	}{
		{"path", incoming, func(r *http.Request) { r.URL.Path = "/other" }, 404},
		{"query", incoming, func(r *http.Request) { r.URL.RawQuery = "tag=demo" }, 404},
		{"method", incoming, func(r *http.Request) { r.Method = "GET" }, 405},
		{"no-auth", incoming, func(r *http.Request) { r.Header.Del("Authorization") }, 401},
		{"bad-auth", incoming, func(r *http.Request) { r.Header.Set("Authorization", "Bearer wrong") }, 401},
		{"two-auth", incoming, func(r *http.Request) { r.Header.Add("Authorization", "Bearer local") }, 401},
		{"mime", incoming, func(r *http.Request) { r.Header.Del("Content-Type") }, 415},
		{"size", strings.Repeat(" ", maxBody+1), nil, 413},
		{"format", "{", nil, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := exercise(a, tc.body, tc.edit)
			if res.Code != tc.code || res.Body.Len() != 0 {
				t.Fatal("invalid response")
			}
		})
	}
}

func TestCredentialFiles(t *testing.T) {
	dir := t.TempDir()
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Chmod(dir, 0700))
	path := filepath.Join(dir, "spt")
	bearer := filepath.Join(dir, "bearer")
	must(os.WriteFile(path, []byte(synthetic+"\n"), 0600))
	must(os.WriteFile(bearer, []byte(strings.Repeat("a", 32)), 0600))
	if v, err := readSecret(dir, "spt"); err != nil || v != synthetic {
		t.Fatal("valid local secret rejected")
	}
	if _, err := readSecret(dir, "bearer"); err != nil {
		t.Fatal("valid bearer rejected")
	}
	reject := func(name string) {
		if _, err := readSecret(dir, name); err == nil {
			t.Fatal("unsafe file accepted")
		}
	}
	for _, v := range []string{"", "abc", "SPT_" + strings.Repeat("a", 50)} {
		must(os.WriteFile(bearer, []byte(v), 0600))
		reject("bearer")
	}
	must(os.Chmod(dir, 0755))
	reject("spt")
	must(os.Chmod(dir, 0700))
	must(os.Chmod(path, 0640))
	reject("spt")
	must(os.Chmod(path, 0600))
	for _, v := range []string{"SPT_", synthetic + "\n" + synthetic, "SPT_" + strings.Repeat("x", 4096)} {
		must(os.WriteFile(path, []byte(v), 0600))
		reject("spt")
	}
	must(os.WriteFile(path, []byte(synthetic), 0600))
	second := filepath.Join(dir, "another")
	must(os.Link(path, second))
	reject("spt")
	must(os.Remove(path))
	must(os.Symlink(second, path))
	reject("spt")
}
