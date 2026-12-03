package tools

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRequest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Test") != "1" || r.Method != "POST" {
			w.WriteHeader(400)
			return
		}
		buf := make([]byte, 16)
		n, _ := r.Body.Read(buf)
		w.Write(buf[:n])
	}))
	defer srv.Close()
	data, status, err := Request(srv.URL, 5, map[string]string{"X-Test": "1"}, []byte("hello"), "POST")
	if err != nil || status != 200 || string(data) != "hello" {
		t.Fatalf("got %q %d %v", data, status, err)
	}
	if _, _, err := Request("http://127.0.0.1:1/", 1, nil, nil, "GET"); err == nil {
		t.Error("expected connection error")
	}
}
