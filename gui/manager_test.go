package gui

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fakeSite imitates the parts of the site the downloader talks to
type fakeSite struct {
	srv      *httptest.Server
	segments int           // segments per video
	delay    time.Duration // per segment
	fetched  int32
}

func newFakeSite(t *testing.T, segments int, delay time.Duration) *fakeSite {
	f := &fakeSite{segments: segments, delay: delay}
	mux := http.NewServeMux()
	mux.HandleFunc("/video/", func(w http.ResponseWriter, r *http.Request) { // page
		fmt.Fprint(w, `<script>window.token = "tok"; window.requestId = "req";</script>`)
	})
	mux.HandleFunc("/api/video/", func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, "/api/video/")
		fmt.Fprintf(w, `{"player":"<source src=\"http://%s/hls/user%s/2024-01-02,13-45/playlist.m3u8\" type=\"x\">"}`, r.Host, id)
	})
	mux.HandleFunc("/hls/", func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/hls/"), "/") // user<id>/date/file
		if strings.HasSuffix(r.URL.Path, "playlist.m3u8") {
			var b strings.Builder
			b.WriteString("#EXTM3U\n")
			for i := 0; i < f.segments+2; i++ { // first and last entry are dropped by the downloader
				fmt.Fprintf(&b, "#EXTINF:2,\nseg%d.ts?uid=abcdefgh&expires=1700001234&request_id=wxyz1234\n", i)
			}
			fmt.Fprint(w, b.String())
			return
		}
		time.Sleep(f.delay)
		atomic.AddInt32(&f.fetched, 1)
		n := strings.TrimSuffix(strings.TrimPrefix(parts[2], "seg"), ".ts")
		fmt.Fprintf(w, "%s-%s;", parts[0], n)
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeSite) link(id int) string { return fmt.Sprintf("%s/video/%d/play", f.srv.URL, id) }

// the file a complete download of video id must contain
func (f *fakeSite) expected(id int) string {
	var b strings.Builder
	for n := 1; n <= f.segments; n++ {
		fmt.Fprintf(&b, "user%d-%d;", id, n)
	}
	return b.String()
}

func newTestManager(t *testing.T) (*Manager, string) {
	dir := t.TempDir()
	m, err := NewManager(filepath.Join(dir, "config.json"), filepath.Join(dir, "downloads"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close(10 * time.Second) })
	err = m.SetSettings(Settings{Cookie: "c=1", UserAgent: "test", ParallelVideos: 2, ParallelSegments: 2, Folder: filepath.Join(dir, "downloads")})
	if err != nil {
		t.Fatal(err)
	}
	return m, dir
}

func waitFor(t *testing.T, what string, cond func(View) bool) View {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		// m is not needed here, the caller closes over it
		time.Sleep(10 * time.Millisecond)
		v := currentView()
		if cond(v) {
			return v
		}
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for %s, summary %+v", what, v.Summary)
		}
	}
}

var currentView func() View

func use(m *Manager) { currentView = func() View { return m.View(0) } }

func item(v View, link string) ItemView {
	for _, it := range v.Items {
		if it.URL == link {
			return it
		}
	}
	return ItemView{}
}

func TestPerVideoControlAndParallelLimit(t *testing.T) {
	site := newFakeSite(t, 30, 25*time.Millisecond)
	m, dir := newTestManager(t)
	use(m)
	var links []string
	for id := 1; id <= 5; id++ {
		links = append(links, site.link(id))
	}
	added, skipped, err := m.AddLinks(links, false)
	if err != nil || len(added) != 5 || len(skipped) != 0 {
		t.Fatalf("add: %v %v %v", added, skipped, err)
	}
	if v := m.View(0); v.Summary.Idle != 5 || v.Summary.Running != 0 {
		t.Fatalf("nothing may start before it is started: %+v", v.Summary)
	}

	// start everything, at most 2 videos run at the same time
	if err := m.Start(nil); err != nil {
		t.Fatal(err)
	}
	v := waitFor(t, "2 running", func(v View) bool { return v.Summary.Running == 2 })
	if v.Summary.Queued != 3 {
		t.Fatalf("expected 3 queued, got %+v", v.Summary)
	}

	// stop one running video: its slot goes to a waiting one
	var stopped string
	for _, it := range v.Items {
		if it.Status == Running {
			stopped = it.URL
			break
		}
	}
	waitFor(t, "some progress", func(v View) bool { return item(v, stopped).SegDone >= 3 })
	m.Stop([]string{stopped})
	v = waitFor(t, "stopped and replaced", func(v View) bool {
		return item(v, stopped).Status == Stopped && v.Summary.Running == 2
	})
	if off := item(v, stopped).Offset; off < 3 {
		t.Fatalf("stopped video must remember its position, offset %d", off)
	}
	if v.Summary.Running > 2 {
		t.Fatalf("limit exceeded: %+v", v.Summary)
	}

	// raising the limit applies at once and starts one more
	s := m.View(0).Settings
	s.ParallelVideos = 3
	if err := m.SetSettings(s); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "3 running", func(v View) bool { return v.Summary.Running == 3 })

	// everything but the stopped video finishes
	waitFor(t, "4 done", func(v View) bool { return v.Summary.Done == 4 })
	if v := m.View(0); item(v, stopped).Status != Stopped {
		t.Fatalf("stopped video must stay stopped: %+v", item(v, stopped))
	}

	// continue it, the file must be complete and in order (no duplicate or missing segment)
	if err := m.Start([]string{stopped}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "all done", func(v View) bool { return v.Summary.Done == 5 })
	for id := 1; id <= 5; id++ {
		got, err := os.ReadFile(filepath.Join(dir, "downloads", fmt.Sprintf("CB_user%d_24-01-02_13-45.ts", id)))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != site.expected(id) {
			t.Errorf("video %d: wrong content\n got %q\nwant %q", id, got, site.expected(id))
		}
	}
}

func TestProgressAndPersistence(t *testing.T) {
	site := newFakeSite(t, 12, 20*time.Millisecond)
	m, dir := newTestManager(t)
	use(m)
	if _, _, err := m.AddLinks([]string{site.link(7)}, true); err != nil {
		t.Fatal(err)
	}
	v := waitFor(t, "download stage", func(v View) bool {
		it := item(v, site.link(7))
		return it.Stage == "download" && it.SegDone > 0 && it.SegDone < it.SegTotal
	})
	it := item(v, site.link(7))
	if it.SegTotal != 12 || it.Percent <= 0 || it.Bytes <= 0 || it.Name != "CB_user7_24-01-02_13-45" {
		t.Errorf("progress info missing: %+v", it)
	}
	waitFor(t, "done", func(v View) bool { return v.Summary.Done == 1 })
	if len(m.View(0).Log) == 0 {
		t.Error("log is empty")
	}

	// the config file stays in the format of the command line version
	data, _ := os.ReadFile(filepath.Join(dir, "config.json"))
	if !strings.Contains(string(data), `"COMPLETE"`) || !strings.Contains(string(data), `"Cookie": "c=1"`) {
		t.Errorf("config.json does not contain progress and settings:\n%s", data)
	}
	m.Close(5 * time.Second)
	m2, err := NewManager(filepath.Join(dir, "config.json"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer m2.Close(time.Second)
	if v := m2.View(0); v.Summary.Done != 1 || !v.Ready || v.Settings.Folder != filepath.Join(dir, "downloads") {
		t.Errorf("reloaded: %+v %+v", v.Summary, v.Settings)
	}
}

func TestFailuresAreReportedPerVideo(t *testing.T) {
	site := newFakeSite(t, 5, 0)
	m, _ := newTestManager(t)
	use(m)
	broken := site.srv.URL + "/nothing/there/play" // no token on the page
	if _, _, err := m.AddLinks([]string{broken, site.link(1)}, true); err != nil {
		t.Fatal(err)
	}
	v := waitFor(t, "one done one failed", func(v View) bool { return v.Summary.Done == 1 && v.Summary.Failed == 1 })
	if it := item(v, broken); it.Status != Failed || it.Error == "" {
		t.Errorf("failed video must say why: %+v", it)
	}
}

func TestStartRequiresCredentials(t *testing.T) {
	dir := t.TempDir()
	m, err := NewManager(filepath.Join(dir, "config.json"), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close(time.Second)
	if _, _, err := m.AddLinks([]string{"https://recu.me/u/video/1/play"}, true); err == nil {
		t.Error("starting without cookie must fail")
	}
	if _, _, err := m.AddLinks([]string{"https://recu.me/u/video/1/play"}, false); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(nil); err == nil {
		t.Error("start without cookie must fail")
	}
	if v := m.View(0); v.Ready || v.Summary.Running != 0 {
		t.Errorf("%+v", v.Summary)
	}
}

func TestAddLinksValidation(t *testing.T) {
	dir := t.TempDir()
	m, _ := NewManager(filepath.Join(dir, "config.json"), dir)
	defer m.Close(time.Second)
	added, skipped, _ := m.AddLinks([]string{
		"https://recu.me/u/video/1/play", "https://recu.me/u/video/1/play/", "https://recu.me/u/video/2/play",
		"ftp://x/video/1/play", "not a url", "https://recu.me/u/profile", "",
	}, false)
	if len(added) != 2 || len(skipped) != 4 {
		t.Errorf("added %v skipped %+v", added, skipped)
	}
	m.Remove([]string{"https://recu.me/u/video/1/play"})
	if v := m.View(0); v.Summary.Total != 1 {
		t.Errorf("remove: %+v", v.Summary)
	}
}

func TestSettingsValidation(t *testing.T) {
	dir := t.TempDir()
	m, _ := NewManager(filepath.Join(dir, "config.json"), dir)
	defer m.Close(time.Second)
	ok := Settings{Cookie: "a", UserAgent: "b", ParallelVideos: 2, ParallelSegments: 4, Folder: dir}
	if err := m.SetSettings(ok); err != nil {
		t.Fatal(err)
	}
	for name, mod := range map[string]func(*Settings){
		"videos 0":    func(s *Settings) { s.ParallelVideos = 0 },
		"videos 99":   func(s *Settings) { s.ParallelVideos = 99 },
		"segments 0":  func(s *Settings) { s.ParallelSegments = 0 },
		"segments 99": func(s *Settings) { s.ParallelSegments = 99 },
		"no folder":   func(s *Settings) { s.Folder = " " },
		"neg res":     func(s *Settings) { s.MaxResolution = -1 },
	} {
		s := ok
		mod(&s)
		if err := m.SetSettings(s); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
	if got := m.View(0).Settings; got.ParallelVideos != 2 || got.ParallelSegments != 4 {
		t.Errorf("invalid settings must not be applied: %+v", got)
	}
}
