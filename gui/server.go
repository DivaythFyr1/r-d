package gui

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

//go:embed static
var staticFiles embed.FS

// Options of Run
type Options struct {
	ConfigPath  string // config file, shared with the command line version
	Folder      string // default download folder
	Port        int    // 0 picks a free port
	OpenBrowser bool
}

// Server serves the interface of a Manager on the loopback interface
type Server struct {
	mgr   *Manager
	token string
	index []byte
	files http.Handler
	hosts map[string]bool
}

// NewServer creates the http handler, token protects the API against other web pages
func NewServer(mgr *Manager, token string) (*Server, error) {
	sub, err := fs.Sub(staticFiles, "static")
	if err != nil {
		return nil, err
	}
	index, err := fs.ReadFile(sub, "index.html")
	if err != nil {
		return nil, err
	}
	return &Server{mgr: mgr, token: token, index: index, files: http.FileServer(http.FS(sub)), hosts: map[string]bool{}}, nil
}

func newToken() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func (s *Server) allowHost(h string) { s.hosts[h] = true }

func (s *Server) tokenOK(got string) bool {
	return subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) == 1
}

// Handler returns the routes
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/api/state", s.api(http.MethodGet, s.handleState))
	mux.HandleFunc("/api/links", s.api(http.MethodPost, s.handleLinks))
	mux.HandleFunc("/api/collect", s.api(http.MethodPost, s.handleCollect))
	mux.HandleFunc("/api/start", s.api(http.MethodPost, s.handleStart))
	mux.HandleFunc("/api/stop", s.api(http.MethodPost, s.handleStop))
	mux.HandleFunc("/api/remove", s.api(http.MethodPost, s.handleRemove))
	mux.HandleFunc("/api/clear-done", s.api(http.MethodPost, s.handleClearDone))
	mux.HandleFunc("/api/settings", s.api(http.MethodPost, s.handleSettings))
	return s.guard(mux)
}

// rejects requests whose Host is not the address of this server (DNS rebinding)
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(s.hosts) > 0 && !s.hosts[r.Host] {
			http.Error(w, "unknown host", http.StatusForbidden)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		// static files are not secret
		s.files.ServeHTTP(w, r)
		return
	}
	if !s.tokenOK(r.URL.Query().Get("token")) {
		http.Error(w, "Open the address printed in the terminal, it contains the access token.", http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write([]byte(strings.Replace(string(s.index), "{{TOKEN}}", s.token, 1)))
}

type apiError struct {
	status int
	err    error
}

func (e apiError) Error() string { return e.err.Error() }

func badRequest(err error) error { return apiError{http.StatusBadRequest, err} }

// wraps a JSON handler: method check, token, error and result encoding
func (s *Server) api(method string, h func(r *http.Request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != method {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !s.tokenOK(r.Header.Get("X-Recu-Token")) {
			http.Error(w, "invalid token", http.StatusForbidden)
			return
		}
		if method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		}
		res, err := h(r)
		w.Header().Set("Content-Type", "application/json")
		if err != nil {
			status := http.StatusInternalServerError
			var ae apiError
			if errors.As(err, &ae) {
				status = ae.status
			} else if errors.Is(err, errNotReady) {
				status = http.StatusConflict
			}
			w.WriteHeader(status)
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		json.NewEncoder(w).Encode(res)
	}
}

func decode(r *http.Request, v any) error {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		return badRequest(fmt.Errorf("ungültige Anfrage: %w", err))
	}
	return nil
}

func (s *Server) handleState(r *http.Request) (any, error) {
	since, _ := strconv.Atoi(r.URL.Query().Get("log"))
	return s.mgr.View(since), nil
}

type linksResult struct {
	Added   []string  `json:"added"`
	Skipped []Skipped `json:"skipped"`
}

func (s *Server) handleLinks(r *http.Request) (any, error) {
	var req struct {
		Text     string `json:"text"` // any number of links separated by whitespace
		StartNow bool   `json:"startNow"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	added, skipped, err := s.mgr.AddLinks(strings.Fields(req.Text), req.StartNow)
	if err != nil {
		return nil, err
	}
	return linksResult{added, skipped}, nil
}

func (s *Server) handleCollect(r *http.Request) (any, error) {
	var req struct {
		URL      string `json:"url"`
		StartNow bool   `json:"startNow"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	added, skipped, err := s.mgr.CollectLinks(req.URL, req.StartNow)
	if err != nil {
		return nil, err
	}
	return linksResult{added, skipped}, nil
}

// the links of a request, empty means all
type urlsRequest struct {
	URLs []string `json:"urls"`
}

func (s *Server) handleStart(r *http.Request) (any, error) {
	var req urlsRequest
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	return struct{}{}, s.mgr.Start(req.URLs)
}

func (s *Server) handleStop(r *http.Request) (any, error) {
	var req urlsRequest
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	s.mgr.Stop(req.URLs)
	return struct{}{}, nil
}

func (s *Server) handleRemove(r *http.Request) (any, error) {
	var req urlsRequest
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	if len(req.URLs) == 0 {
		return nil, badRequest(errors.New("keine Links angegeben"))
	}
	s.mgr.Remove(req.URLs)
	return struct{}{}, nil
}

func (s *Server) handleClearDone(r *http.Request) (any, error) {
	s.mgr.ClearDone()
	return struct{}{}, nil
}

func (s *Server) handleSettings(r *http.Request) (any, error) {
	var req Settings
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	if err := s.mgr.SetSettings(req); err != nil {
		return nil, badRequest(err)
	}
	return struct{}{}, nil
}

// Run serves the interface until ctx is cancelled, then stops all downloads
func Run(ctx context.Context, opts Options) error {
	mgr, err := NewManager(opts.ConfigPath, opts.Folder)
	if err != nil {
		return err
	}
	token, err := newToken()
	if err != nil {
		return err
	}
	srv, err := NewServer(mgr, token)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(opts.Port)))
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	srv.allowHost(fmt.Sprintf("127.0.0.1:%d", port))
	srv.allowHost(fmt.Sprintf("localhost:%d", port))
	address := fmt.Sprintf("http://127.0.0.1:%d/?token=%s", port, token)
	fmt.Printf("Recu GUI: %s\nConfig: %s\nCtrl+C stops all downloads and quits\n", address, mgr.ConfigPath())
	if opts.OpenBrowser {
		if err := openBrowser(address); err != nil {
			fmt.Println("Could not open the browser, open the address above yourself:", err)
		}
	}
	httpServer := &http.Server{Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	errCh := make(chan error, 1)
	go func() { errCh <- httpServer.Serve(ln) }()
	select {
	case err = <-errCh:
	case <-ctx.Done():
		fmt.Println("\nStopping downloads...")
	}
	mgr.Close(15 * time.Second)
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	httpServer.Shutdown(shutdownCtx)
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	return err
}

func openBrowser(address string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", address).Start()
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", address).Start()
	default:
		return exec.Command("xdg-open", address).Start()
	}
}
