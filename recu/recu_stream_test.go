package recu

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"recurbate/config/state"
	"recurbate/playlist"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func fastSleeps(t *testing.T) {
	oldRate, oldRetry := rateLimitSleep, retrySleep
	rateLimitSleep, retrySleep = time.Microsecond, time.Microsecond
	t.Cleanup(func() { rateLimitSleep, retrySleep = oldRate, oldRetry })
}

func drain(ch chan error) {
	go func() {
		for range ch {
		}
	}()
}

func TestUniqueFilename(t *testing.T) {
	taken := map[string]bool{"a": true, "a(1)": true}
	exists := func(n string) bool { return taken[n] }
	if got := uniqueFilename("a", exists); got != "a(2)" {
		t.Error(got)
	}
	if got := uniqueFilename("b", exists); got != "b" {
		t.Error(got)
	}
}

func TestMuxDownloadLoopRecoversFromRateLimit(t *testing.T) {
	fastSleeps(t)
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&calls, 1) <= 3 {
			w.WriteHeader(429)
			return
		}
		w.Write([]byte("segment"))
	}))
	defer srv.Close()
	errCh := make(chan error)
	drain(errCh)
	data, err := muxDownloadLoop(context.Background(), srv.URL, nil, 5, 2, errCh)
	if err != nil || string(data) != "segment" {
		t.Fatalf("got %q, %v", data, err)
	}
}

func TestMuxDownloadLoopRetriesServerErrors(t *testing.T) {
	fastSleeps(t)
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(500)
	}))
	defer srv.Close()
	errCh := make(chan error)
	drain(errCh)
	if _, err := muxDownloadLoop(context.Background(), srv.URL, nil, 5, 2, errCh); err == nil {
		t.Fatal("expected error")
	}
	if got := atomic.LoadInt32(&calls); got != 3 {
		t.Errorf("expected 3 requests, got %d", got)
	}
}

func TestMuxDownloadLoopStopsWhenCancelled(t *testing.T) {
	fastSleeps(t)
	started := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-r.Context().Done() // hangs until the client gives up
	}))
	defer srv.Close()
	errCh := make(chan error)
	drain(errCh)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := muxDownloadLoop(ctx, srv.URL, nil, 30, 5, errCh)
		done <- err
	}()
	<-started
	cancel()
	select {
	case err := <-done:
		if err != context.Canceled {
			t.Errorf("expected context.Canceled, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("muxDownloadLoop did not stop after cancel")
	}
}

// test server: /<n> returns "seg<n>;", earlier segments are slower so that
// downloads finish out of order. fail is the segment answering 404, -1 for none.
func segmentServer(t *testing.T, fail int, inFlight, maxInFlight *int32) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/"))
		cur := atomic.AddInt32(inFlight, 1)
		defer atomic.AddInt32(inFlight, -1)
		for {
			m := atomic.LoadInt32(maxInFlight)
			if cur <= m || atomic.CompareAndSwapInt32(maxInFlight, m, cur) {
				break
			}
		}
		time.Sleep(time.Duration(20-n%20) * time.Millisecond)
		if n == fail {
			w.WriteHeader(404)
			return
		}
		fmt.Fprintf(w, "seg%d;", n)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newMuxFixture(t *testing.T, srv *httptest.Server, segments, workers int) (*state.Video, *state.Config) {
	fastSleeps(t)
	list := make([]string, segments)
	for i := range list {
		list[i] = fmt.Sprintf("%s/%d", srv.URL, i)
	}
	conf := &state.Config{Wd: t.TempDir(), Workers: workers, ErrCh: make(chan error), MsgCh: make(chan string)}
	drain(conf.ErrCh)
	go func() {
		for range conf.MsgCh {
		}
	}()
	video := &state.Video{
		Section:  [2]float32{0, 100},
		Playlist: playlist.Playlist{List: list, Filename: "out", M3u8: []byte("x")},
	}
	return video, conf
}

func expected(from, to int) string {
	var b strings.Builder
	for i := from; i < to; i++ {
		fmt.Fprintf(&b, "seg%d;", i)
	}
	return b.String()
}

func TestMuxWritesSegmentsInOrder(t *testing.T) {
	for _, workers := range []int{1, 4, 8} {
		var inFlight, maxInFlight int32
		srv := segmentServer(t, -1, &inFlight, &maxInFlight)
		video, conf := newMuxFixture(t, srv, 30, workers)
		if err := Mux(video, conf); err != nil {
			t.Fatalf("workers=%d: %v", workers, err)
		}
		got, _ := os.ReadFile(filepath.Join(conf.Wd, "out.ts"))
		if string(got) != expected(0, 30) {
			t.Errorf("workers=%d: wrong file content %q", workers, got)
		}
		if !video.State.Complete {
			t.Errorf("workers=%d: video not marked complete", workers)
		}
		if m := atomic.LoadInt32(&maxInFlight); int(m) > workers {
			t.Errorf("workers=%d: %d requests in flight", workers, m)
		} else if workers > 1 && m < 2 {
			t.Errorf("workers=%d: downloads were not parallel", workers)
		}
	}
}

func TestMuxStopsAtFailedSegment(t *testing.T) {
	var inFlight, maxInFlight int32
	srv := segmentServer(t, 7, &inFlight, &maxInFlight)
	video, conf := newMuxFixture(t, srv, 20, 4)
	err := Mux(video, conf)
	if err == nil {
		t.Fatal("expected error")
	}
	got, _ := os.ReadFile(filepath.Join(conf.Wd, "out.ts"))
	if string(got) != expected(0, 7) {
		t.Errorf("only the segments before the failure may be written, got %q", got)
	}
	if video.Offset != 7 || video.State.Complete {
		t.Errorf("offset %d, complete %v", video.Offset, video.State.Complete)
	}
}

func TestMuxResumesAtOffsetAndHonoursSection(t *testing.T) {
	var inFlight, maxInFlight int32
	srv := segmentServer(t, -1, &inFlight, &maxInFlight)
	video, conf := newMuxFixture(t, srv, 20, 4)
	video.Section = [2]float32{50, 100}
	if err := Mux(video, conf); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(conf.Wd, "out.ts"))
	if string(got) != expected(10, 20) {
		t.Errorf("section: got %q", got)
	}
	// continue a previous run at segment 15
	video2, conf2 := newMuxFixture(t, srv, 20, 4)
	os.WriteFile(filepath.Join(conf2.Wd, "out.ts"), []byte(expected(0, 15)), 0666)
	video2.Offset, video2.ImportedOffset = 15, true
	if err := Mux(video2, conf2); err != nil {
		t.Fatal(err)
	}
	got, _ = os.ReadFile(filepath.Join(conf2.Wd, "out.ts"))
	if string(got) != expected(0, 20) {
		t.Errorf("resume: got %q", got)
	}
}
