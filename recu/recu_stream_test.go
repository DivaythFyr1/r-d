package recu

import (
	"net/http"
	"net/http/httptest"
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
	var data []byte
	if err := muxDownloadLoop(&data, srv.URL, nil, 5, 2, errCh); err != nil || string(data) != "segment" {
		t.Fatalf("got %q, %v", data, err)
	}
}

func TestMuxDownloadLoopGivesUpOnEndlessRateLimit(t *testing.T) {
	fastSleeps(t)
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(429)
	}))
	defer srv.Close()
	errCh := make(chan error)
	drain(errCh)
	var data []byte
	if err := muxDownloadLoop(&data, srv.URL, nil, 5, 2, errCh); err == nil {
		t.Fatal("expected error")
	}
	if got := atomic.LoadInt32(&calls); got != maxRateLimitRetries+1 {
		t.Errorf("expected %d requests, got %d", maxRateLimitRetries+1, got)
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
	var data []byte
	if err := muxDownloadLoop(&data, srv.URL, nil, 5, 2, errCh); err == nil {
		t.Fatal("expected error")
	}
	if got := atomic.LoadInt32(&calls); got != 3 {
		t.Errorf("expected 3 requests, got %d", got)
	}
}
