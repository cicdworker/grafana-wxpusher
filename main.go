// A loopback-only adapter for Grafana and Prometheus Alertmanager. No flags means offline replay.
package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	endpoint = "https://wxpusher.zjiecode.com/api/send/message/simple-push"
	maxBody  = 1 << 20
	maxReply = 64 << 10
)

var (
	aliasPattern  = regexp.MustCompile(`^[\p{Han}a-zA-Z0-9-]{1,16}$`)
	bearerPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{32,128}$`)
	tokenPattern  = regexp.MustCompile(`^SPT_[a-zA-Z0-9_-]+$`)
	badSecret     = errors.New("check the private configuration directory and file")
	badAlert      = errors.New("invalid webhook payload for selected source")
)

// One listener accepts exactly one path and one webhook version. A new source
// cannot fall back to another source's private files, even on a shared host.
type profile struct {
	path, version, directory, defaultAlias string
	defaultPort                            int
}

var (
	grafana      = profile{"/grafana", "1", ".grafana-wxpusher", "Grafana", 9187}
	alertmanager = profile{"/alertmanager", "4", ".alertmanager-wxpusher", "Alertmanager", 19187}
)

func sourceProfile(source string) (profile, error) {
	switch source {
	case "grafana":
		return grafana, nil
	case "alertmanager":
		return alertmanager, nil
	default:
		return profile{}, errors.New("source must be grafana or alertmanager")
	}
}

// Deliberately omit labels, annotations, links, titles and raw messages.
type notification struct {
	Version   string `json:"version"`
	Status    string `json:"status"`
	Truncated *int   `json:"truncatedAlerts"`
	Alerts    []struct {
		Status string `json:"status"`
	} `json:"alerts"`
}

func (p profile) describe(body []byte, alias string) (string, error) {
	var n notification
	if json.Unmarshal(body, &n) != nil || n.Version != p.version || len(n.Alerts) == 0 ||
		n.Truncated == nil || *n.Truncated < 0 || !aliasPattern.MatchString(alias) {
		return "", badAlert
	}
	firing, resolved := 0, 0
	for _, alert := range n.Alerts {
		switch alert.Status {
		case "firing":
			firing++
		case "resolved":
			resolved++
		default:
			return "", badAlert
		}
	}
	if n.Status != "firing" && n.Status != "resolved" ||
		n.Status == "resolved" && firing != 0 ||
		n.Status == "firing" && firing == 0 && *n.Truncated == 0 {
		return "", badAlert
	}
	prefix := "【" + alias + "】"
	if *n.Truncated > 0 {
		return fmt.Sprintf("%s已截断 %d 条，当前可见触发 %d 条，恢复 %d 条。", prefix, *n.Truncated, firing, resolved), nil
	}
	if firing == 0 {
		return fmt.Sprintf("%s本组恢复 %d 条。", prefix, resolved), nil
	}
	return fmt.Sprintf("%s触发 %d 条，恢复 %d 条。", prefix, firing, resolved), nil
}

// Require a dedicated, private POSIX directory and a single-link regular file.
func readSecret(dir, name string) (string, error) {
	validOwner := func(fi os.FileInfo) bool {
		meta, ok := fi.Sys().(*syscall.Stat_t)
		return ok && int(meta.Uid) == os.Geteuid()
	}
	folder, err := os.Lstat(dir)
	if err != nil || !folder.IsDir() || folder.Mode().Perm() != 0700 || !validOwner(folder) {
		return "", badSecret
	}
	path := filepath.Join(dir, name)
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() || before.Mode().Perm() != 0600 ||
		!validOwner(before) || before.Sys().(*syscall.Stat_t).Nlink != 1 {
		return "", badSecret
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", badSecret
	}
	defer f.Close()
	after, err := f.Stat()
	if err != nil || !os.SameFile(before, after) || after.Mode().Perm() != 0600 ||
		!validOwner(after) || after.Sys().(*syscall.Stat_t).Nlink != 1 {
		return "", badSecret
	}
	data, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(data) > 4096 {
		return "", badSecret
	}
	value := strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r")
	switch name {
	case "bearer":
		if bearerPattern.MatchString(value) && !strings.HasPrefix(value, "SPT_") {
			return value, nil
		}
	case "spt":
		if tokenPattern.MatchString(value) {
			return value, nil
		}
	}
	return "", badSecret
}

type outcome struct {
	Code    int             `json:"code"`
	Success json.RawMessage `json:"success"`
}

func (o outcome) accepted() bool {
	return o.Code == 1000 && (o.Success == nil || string(o.Success) == "true")
}

func client() *http.Client {
	return &http.Client{
		Timeout:       6 * time.Second,
		Transport:     &http.Transport{MaxConnsPerHost: 4, IdleConnTimeout: 30 * time.Second},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func push(ctx context.Context, c *http.Client, spt, text string) bool {
	data, err := json.Marshal(map[string]any{"spt": spt, "contentType": 1, "content": text})
	if err != nil {
		return false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(data))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	resp, err := c.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	reply, err := io.ReadAll(io.LimitReader(resp.Body, maxReply+1))
	var result struct {
		outcome
		Data []outcome `json:"data"`
	}
	return err == nil && len(reply) <= maxReply && json.Unmarshal(reply, &result) == nil &&
		result.accepted() && len(result.Data) == 1 && result.Data[0].accepted()
}

type adapter struct {
	profile       profile
	alias, bearer string
	preview       io.Writer
	deliver       func(context.Context, string) bool
}

func (a adapter) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.EscapedPath() != a.profile.path || r.URL.RawQuery != "" || r.URL.ForceQuery {
		w.WriteHeader(404)
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(405)
		return
	}
	auth := r.Header.Values("Authorization")
	if len(auth) != 1 || subtle.ConstantTimeCompare([]byte(auth[0]), []byte("Bearer "+a.bearer)) != 1 {
		w.WriteHeader(401)
		return
	}
	kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || kind != "application/json" {
		w.WriteHeader(415)
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil || len(raw) > maxBody {
		w.WriteHeader(413)
		return
	}
	text, err := a.profile.describe(raw, a.alias)
	if err != nil {
		w.WriteHeader(400)
		return
	}
	if a.deliver == nil {
		fmt.Fprintln(a.preview, "本地预览", text)
	} else if !a.deliver(r.Context(), text) {
		w.WriteHeader(502)
		return
	}
	w.WriteHeader(204)
}

var samples = []string{
	`{"version":"1","status":"firing","truncatedAlerts":0,"alerts":[{"status":"firing"},{"status":"firing"},{"status":"firing"}]}`,
	`{"version":"1","status":"firing","truncatedAlerts":0,"alerts":[{"status":"firing"},{"status":"resolved"},{"status":"resolved"}]}`,
	`{"version":"1","status":"resolved","truncatedAlerts":0,"alerts":[{"status":"resolved"}]}`,
	`{"version":"1","status":"resolved","truncatedAlerts":2,"alerts":[{"status":"resolved"}]}`,
}

func run() error {
	source := flag.String("source", "grafana", "webhook source: grafana or alertmanager")
	listen := flag.Bool("listen", false, "serve on 127.0.0.1")
	send := flag.Bool("send", false, "actually send personal notifications (requires -listen)")
	alias := flag.String("alias", "", "public alias for this contact point")
	var port int
	flag.Func("port", "loopback port (Grafana 9187, Alertmanager 19187)", func(raw string) error {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1024 || n > 65535 {
			return errors.New("expected a port between 1024 and 65535")
		}
		port = n
		return nil
	})
	flag.Parse()
	p, err := sourceProfile(*source)
	if err != nil {
		return err
	}
	if port == 0 {
		port = p.defaultPort
	}
	if flag.NArg() != 0 || (*alias != "" && !aliasPattern.MatchString(*alias)) {
		return errors.New("check the public alias, port and arguments")
	}
	if !*listen {
		if *send {
			return errors.New("-send requires -listen")
		}
		if *alias == "" {
			*alias = "演练"
		}
		for _, s := range samples {
			raw := strings.Replace(s, `"version":"1"`, `"version":"`+p.version+`"`, 1)
			text, err := p.describe([]byte(raw), *alias)
			if err != nil {
				return err
			}
			fmt.Println(text)
		}
		return nil
	}
	if *alias == "" {
		*alias = p.defaultAlias
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return badSecret
	}
	dir := filepath.Join(home, p.directory)
	bearer, err := readSecret(dir, "bearer")
	if err != nil {
		return err
	}
	a := adapter{profile: p, alias: *alias, bearer: bearer, preview: os.Stdout}
	mode := "本地预览"
	if *send {
		if _, err = readSecret(dir, "spt"); err != nil {
			return err
		}
		c := client()
		a.deliver = func(ctx context.Context, text string) bool {
			spt, err := readSecret(dir, "spt")
			return err == nil && push(ctx, c, spt, text)
		}
		mode = "已启用实发"
	}
	srv := http.Server{
		Addr: fmt.Sprintf("127.0.0.1:%d", port), Handler: a,
		ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 6 * time.Second,
		WriteTimeout: 15 * time.Second, IdleTimeout: 25 * time.Second,
		MaxHeaderBytes: 16 << 10, ErrorLog: log.New(io.Discard, "", 0),
	}
	listener, err := net.Listen("tcp4", srv.Addr)
	if err != nil {
		return errors.New("check the local listener and port")
	}
	fmt.Printf("%s · http://%s%s\n", mode, srv.Addr, p.path)
	if srv.Serve(listener) != nil {
		return errors.New("check the local listener and port")
	}
	return nil
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
