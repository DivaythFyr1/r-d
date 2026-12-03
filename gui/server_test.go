package gui

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newTestServer(t *testing.T) (*httptest.Server, *Manager, string) {
	dir := t.TempDir()
	m, err := NewManager(filepath.Join(dir, "config.json"), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close(5 * time.Second) })
	s, err := NewServer(m, "secret-token")
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return ts, m, "secret-token"
}

func call(t *testing.T, ts *httptest.Server, method, path, token string, body any) (int, map[string]any) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, ts.URL+path, rd)
	if token != "" {
		req.Header.Set("X-Recu-Token", token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

func TestAPIRequiresToken(t *testing.T) {
	ts, _, token := newTestServer(t)
	for _, c := range []struct{ method, path string }{
		{"GET", "/api/state"}, {"POST", "/api/start"}, {"POST", "/api/stop"}, {"POST", "/api/settings"},
		{"POST", "/api/links"}, {"POST", "/api/collect"}, {"POST", "/api/remove"},
	} {
		if code, _ := call(t, ts, c.method, c.path, "", map[string]any{}); code != http.StatusForbidden {
			t.Errorf("%s %s without token: %d", c.method, c.path, code)
		}
		if code, _ := call(t, ts, c.method, c.path, "wrong", map[string]any{}); code != http.StatusForbidden {
			t.Errorf("%s %s with wrong token: %d", c.method, c.path, code)
		}
	}
	if code, _ := call(t, ts, "GET", "/api/state", token, nil); code != 200 {
		t.Errorf("state with token: %d", code)
	}
	if code, _ := call(t, ts, "POST", "/api/state", token, nil); code != http.StatusMethodNotAllowed {
		t.Errorf("wrong method: %d", code)
	}
}

func TestIndexNeedsTokenAndInjectsIt(t *testing.T) {
	ts, _, token := newTestServer(t)
	res, _ := http.Get(ts.URL + "/")
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("index without token: %d", res.StatusCode)
	}
	res, _ = http.Get(ts.URL + "/?token=" + token)
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != 200 || !strings.Contains(string(body), `content="`+token+`"`) || strings.Contains(string(body), "{{TOKEN}}") {
		t.Errorf("index: %d %s", res.StatusCode, body)
	}
	for _, f := range []string{"/app.js", "/style.css"} {
		res, _ := http.Get(ts.URL + f)
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode != 200 || len(b) == 0 || strings.Contains(string(b), token) {
			t.Errorf("%s: %d", f, res.StatusCode)
		}
	}
}

func TestHostIsChecked(t *testing.T) {
	dir := t.TempDir()
	m, _ := NewManager(filepath.Join(dir, "config.json"), dir)
	defer m.Close(time.Second)
	s, _ := NewServer(m, "t")
	s.allowHost("127.0.0.1:1234")
	for host, want := range map[string]int{"127.0.0.1:1234": 200, "evil.example:1234": 403, "127.0.0.1:99": 403} {
		req := httptest.NewRequest("GET", "/api/state", nil)
		req.Host = host
		req.Header.Set("X-Recu-Token", "t")
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("host %s: %d, want %d", host, rec.Code, want)
		}
	}
}

func TestAPIFlow(t *testing.T) {
	ts, _, token := newTestServer(t)
	code, out := call(t, ts, "POST", "/api/links", token, map[string]any{"text": "https://recu.me/u/video/1/play\nhttps://recu.me/u/video/2/play  bad"})
	if code != 200 || len(out["added"].([]any)) != 2 || len(out["skipped"].([]any)) != 1 {
		t.Fatalf("links: %d %v", code, out)
	}
	// starting without cookie is a conflict with a readable message
	if code, out := call(t, ts, "POST", "/api/start", token, map[string]any{}); code != http.StatusConflict || out["error"] == "" {
		t.Errorf("start: %d %v", code, out)
	}
	if code, out := call(t, ts, "POST", "/api/settings", token, map[string]any{"cookie": "c", "userAgent": "u", "parallelVideos": 0, "parallelSegments": 4, "folder": t.TempDir()}); code != 400 || out["error"] == "" {
		t.Errorf("invalid settings: %d %v", code, out)
	}
	code, _ = call(t, ts, "POST", "/api/settings", token, map[string]any{"cookie": "c", "userAgent": "u", "parallelVideos": 3, "parallelSegments": 5, "folder": t.TempDir()})
	if code != 200 {
		t.Fatalf("settings: %d", code)
	}
	_, out = call(t, ts, "GET", "/api/state", token, nil)
	settings := out["settings"].(map[string]any)
	if settings["parallelVideos"].(float64) != 3 || out["ready"] != true || len(out["items"].([]any)) != 2 {
		t.Errorf("state: %v", out)
	}
	if code, _ := call(t, ts, "POST", "/api/remove", token, map[string]any{"urls": []string{}}); code != 400 {
		t.Errorf("remove without urls: %d", code)
	}
	call(t, ts, "POST", "/api/remove", token, map[string]any{"urls": []string{"https://recu.me/u/video/1/play"}})
	_, out = call(t, ts, "GET", "/api/state", token, nil)
	if len(out["items"].([]any)) != 1 {
		t.Errorf("after remove: %v", out["items"])
	}
}
