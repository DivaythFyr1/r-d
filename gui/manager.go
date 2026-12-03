// Package gui contains a local web interface that controls the downloads.
//
// The Manager owns the queue. Every video is downloaded by its own goroutine
// with its own context, so videos can be started and stopped one by one while
// the others keep running. A small scheduler keeps the number of videos that
// run at the same time below a limit that can be changed at any time.
package gui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"recurbate/config"
	"recurbate/config/state"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Status of a queue entry
type Status string

const (
	Idle    Status = "idle"    // added, not started
	Queued  Status = "queued"  // waits for a free slot
	Running Status = "running" // being downloaded
	Stopped Status = "stopped" // stopped by the user, continues where it stopped
	Done    Status = "done"
	Failed  Status = "failed"
)

// Options of the config file only used by the GUI, the CLI ignores them
const (
	OptionFolder         = "Download Folder"
	OptionParallelVideos = "Parallel Videos"
)

const (
	DefaultParallelVideos = 2
	MaxParallelVideos     = 8
	logLimit              = 1000
)

// Item is one video in the queue
type Item struct {
	URL        string
	sectionRef []any
	status     Status
	offset     int // next segment to download, where a stopped or failed video continues

	name     string
	stage    string
	percent  float32
	speed    float32 // bytes per second
	etaMin   float32
	segDone  int
	segTotal int
	bytes    int64
	errKind  string
	errText  string
	started  time.Time

	cancel         context.CancelFunc
	removeWhenDone bool
}

// Settings are the options shown in the GUI
type Settings struct {
	Cookie           string `json:"cookie"`
	UserAgent        string `json:"userAgent"`
	MaxResolution    int    `json:"maxResolution"` // 0 = highest available
	ParallelVideos   int    `json:"parallelVideos"`
	ParallelSegments int    `json:"parallelSegments"`
	Folder           string `json:"folder"`
}

// LogLine is a line of the log, N counts up for the whole runtime
type LogLine struct {
	N    int    `json:"n"`
	Time string `json:"time"`
	Text string `json:"text"`
}

// ItemView is the public state of an Item
type ItemView struct {
	URL      string  `json:"url"`
	Name     string  `json:"name"`
	Status   Status  `json:"status"`
	Stage    string  `json:"stage"`
	Percent  float64 `json:"percent"`
	Speed    float64 `json:"speed"` // bytes per second
	EtaSec   float64 `json:"etaSec"`
	SegDone  int     `json:"segDone"`
	SegTotal int     `json:"segTotal"`
	Bytes    int64   `json:"bytes"`
	Offset   int     `json:"offset"`
	ErrKind  string  `json:"errKind,omitempty"`
	Error    string  `json:"error,omitempty"`
	Elapsed  float64 `json:"elapsedSec"`
}

// Summary counts the queue
type Summary struct {
	Total   int     `json:"total"`
	Idle    int     `json:"idle"`
	Queued  int     `json:"queued"`
	Running int     `json:"running"`
	Stopped int     `json:"stopped"`
	Done    int     `json:"done"`
	Failed  int     `json:"failed"`
	Speed   float64 `json:"speed"` // bytes per second of all running videos
}

// View is everything the interface shows
type View struct {
	Items    []ItemView `json:"items"`
	Summary  Summary    `json:"summary"`
	Settings Settings   `json:"settings"`
	Log      []LogLine  `json:"log"`
	LogNext  int        `json:"logNext"`
	Ready    bool       `json:"ready"` // cookie and user agent are filled in
}

// Skipped is a link that was not added
type Skipped struct {
	URL    string `json:"url"`
	Reason string `json:"reason"`
}

// Manager holds the queue and runs the downloads
type Manager struct {
	mu         sync.Mutex
	configPath string
	js         state.Json
	items      []*Item
	logLines   []LogLine
	logCount   int
	wg         sync.WaitGroup
	closed     bool
	stopSaver  chan struct{}
}

var (
	errNotReady = errors.New("Cookie und User-Agent müssen in den Einstellungen ausgefüllt sein")
	ansiRegex   = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)
)

// NewManager loads (or creates) the config file at configPath.
// defaultFolder is used for downloads when the config has no folder yet.
func NewManager(configPath, defaultFolder string) (*Manager, error) {
	abs, err := filepath.Abs(configPath)
	if err != nil {
		return nil, err
	}
	m := &Manager{configPath: abs, stopSaver: make(chan struct{})}
	if data, err := os.ReadFile(abs); err == nil {
		if err := m.loadJson(data); err != nil {
			return nil, fmt.Errorf("%s: %w", abs, err)
		}
	} else if os.IsNotExist(err) {
		m.js = state.DefaultJson()
	} else {
		return nil, err
	}
	m.ensureMaps()
	if m.js.Options[OptionFolder] == "" {
		if defaultFolder == "" {
			if defaultFolder, err = os.Getwd(); err != nil {
				return nil, err
			}
		}
		m.js.Options[OptionFolder], _ = filepath.Abs(defaultFolder)
	}
	m.items = m.itemsFromJson()
	go m.saver()
	return m, nil
}

func (m *Manager) ensureMaps() {
	if m.js.Header == nil {
		m.js.Header = map[string]string{}
	}
	if m.js.Options == nil {
		m.js.Options = map[string]string{}
	}
}

// ConfigPath returns the config file in use
func (m *Manager) ConfigPath() string { return m.configPath }

// ---- queue ----

func urlOfEntry(entry any) string {
	switch e := entry.(type) {
	case string:
		return e
	case []any:
		if len(e) > 0 {
			if s, ok := e[0].(string); ok {
				return s
			}
		}
	}
	return ""
}

// builds the queue from the json read from the config file
func (m *Manager) itemsFromJson() (items []*Item) {
	for _, entry := range m.js.Urls {
		if urlOfEntry(entry) == "" {
			continue
		}
		v, err := state.NewVideo(entry, m.js.Header, m.js.MaxResolution())
		if err != nil {
			m.logf("Ungültiger Eintrag %v ignoriert: %v", entry, err)
			continue
		}
		it := &Item{URL: v.Url, sectionRef: v.SectionRef(), status: Idle, offset: v.Offset}
		switch {
		case v.State.Complete:
			it.status, it.percent = Done, 100
		case v.Offset > 0:
			it.status = Stopped
		}
		items = append(items, it)
	}
	return
}

// the json that is written to the config file
func (m *Manager) jsonLocked() state.Json {
	js := m.js
	js.Urls = make([]any, 0, len(m.items))
	for _, it := range m.items {
		fail := it.status == Stopped || it.status == Failed
		if it.status == Running || it.status == Queued { // continue where it stopped
			fail = it.offset > 0
		}
		js.Urls = append(js.Urls, state.JsonEntry(it.URL, it.sectionRef, it.status == Done, fail, it.offset))
	}
	return js
}

func (m *Manager) saveLocked() {
	js := m.jsonLocked()
	if err := js.SaveJson("", m.configPath, false); err != nil {
		m.logLocked(fmt.Sprintf("Konfiguration konnte nicht gespeichert werden: %v", err))
	}
}

// saves the progress of running videos from time to time
func (m *Manager) saver() {
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			m.mu.Lock()
			for _, it := range m.items {
				if it.status == Running {
					m.saveLocked()
					break
				}
			}
			m.mu.Unlock()
		case <-m.stopSaver:
			return
		}
	}
}

func (m *Manager) find(u string) *Item {
	for _, it := range m.items {
		if it.URL == u {
			return it
		}
	}
	return nil
}

// checks a pasted link
func normalizeLink(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", errors.New("keine gültige http(s)-Adresse")
	}
	if !strings.HasSuffix(strings.TrimRight(u.Path, "/"), "/play") {
		return "", errors.New("kein Video-Link (muss auf /play enden)")
	}
	return strings.TrimRight(raw, "/"), nil
}

// AddLinks appends links to the queue and optionally starts them right away
func (m *Manager) AddLinks(links []string, startNow bool) (added []string, skipped []Skipped, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if startNow && !m.readyLocked() {
		return nil, nil, errNotReady
	}
	for _, raw := range links {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		link, err := normalizeLink(raw)
		if err != nil {
			skipped = append(skipped, Skipped{raw, err.Error()})
			continue
		}
		if m.find(link) != nil {
			skipped = append(skipped, Skipped{link, "bereits in der Liste"})
			continue
		}
		it := &Item{URL: link, status: Idle}
		if startNow {
			it.status = Queued
		}
		m.items = append(m.items, it)
		added = append(added, link)
	}
	if len(added) > 0 {
		m.saveLocked()
		m.scheduleLocked()
	}
	return
}

// CollectLinks reads the video links from a profile page and adds them
func (m *Manager) CollectLinks(page string, startNow bool) (added []string, skipped []Skipped, err error) {
	m.mu.Lock()
	if !m.readyLocked() {
		m.mu.Unlock()
		return nil, nil, errNotReady
	}
	js := m.js
	js.Header = copyMap(m.js.Header)
	m.mu.Unlock()
	page = strings.TrimSpace(page)
	if u, perr := url.Parse(page); perr != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, nil, errors.New("keine gültige http(s)-Adresse")
	}
	links, err := js.CollectLinks(page)
	if err != nil {
		return nil, nil, err
	}
	if len(links) == 0 {
		return nil, nil, errors.New("auf der Seite wurden keine Videos gefunden")
	}
	return m.AddLinks(links, startNow)
}

// Start queues the given links, all that are not running or done if none is given
func (m *Manager) Start(links []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.readyLocked() {
		return errNotReady
	}
	for _, it := range m.targetsLocked(links) {
		switch it.status {
		case Idle, Stopped, Failed:
			it.status = Queued
			it.errKind, it.errText = "", ""
		}
	}
	m.saveLocked()
	m.scheduleLocked()
	return nil
}

// Stop stops the given links, all if none is given. Videos continue where they stopped.
func (m *Manager) Stop(links []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, it := range m.targetsLocked(links) {
		switch it.status {
		case Queued:
			it.status = Stopped
		case Running:
			if it.cancel != nil {
				it.cancel()
			}
		}
	}
	m.saveLocked()
}

// Remove deletes links from the queue, running ones are stopped first
func (m *Manager) Remove(links []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	targets := m.targetsLocked(links)
	for _, it := range targets {
		if it.status == Running {
			it.removeWhenDone = true
			if it.cancel != nil {
				it.cancel()
			}
		}
	}
	kept := m.items[:0]
	for _, it := range m.items {
		drop := false
		for _, t := range targets {
			if t == it && it.status != Running {
				drop = true
			}
		}
		if !drop {
			kept = append(kept, it)
		}
	}
	m.items = kept
	m.saveLocked()
}

// ClearDone removes all finished videos from the queue
func (m *Manager) ClearDone() {
	m.mu.Lock()
	defer m.mu.Unlock()
	kept := m.items[:0]
	for _, it := range m.items {
		if it.status != Done {
			kept = append(kept, it)
		}
	}
	m.items = kept
	m.saveLocked()
}

// the items for the given links, all items if none is given
func (m *Manager) targetsLocked(links []string) []*Item {
	if len(links) == 0 {
		return append([]*Item(nil), m.items...)
	}
	var out []*Item
	for _, l := range links {
		if it := m.find(l); it != nil {
			out = append(out, it)
		}
	}
	return out
}

// ---- scheduler ----

// starts queued videos while fewer than the allowed number are running
func (m *Manager) scheduleLocked() {
	if m.closed {
		return
	}
	running := 0
	for _, it := range m.items {
		if it.status == Running {
			running++
		}
	}
	limit := m.parallelVideosLocked()
	for _, it := range m.items {
		if running >= limit {
			return
		}
		if it.status == Queued {
			m.launchLocked(it)
			running++
		}
	}
}

func (m *Manager) launchLocked(it *Item) {
	entry := state.JsonEntry(it.URL, it.sectionRef, false, it.offset > 0, it.offset)
	video, err := state.NewVideo(entry, copyMap(m.js.Header), m.js.MaxResolution())
	if err != nil {
		it.status, it.errKind, it.errText = Failed, state.ErrOther, err.Error()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	video.Ctx = ctx
	it.cancel = cancel
	it.status, it.stage = Running, "queued"
	it.started = time.Now()
	it.errKind, it.errText = "", ""
	it.percent, it.speed, it.etaMin, it.segDone, it.segTotal, it.bytes = 0, 0, 0, 0, 0, 0
	conf := &state.Config{
		Wd:       m.js.Options[OptionFolder],
		Workers:  m.js.ParallelSegments(),
		ErrCh:    make(chan error),
		MsgCh:    make(chan string),
		OnUpdate: func(v *state.Video) { m.update(it, v) },
	}
	m.wg.Add(1)
	go m.run(it, &video, conf)
}

// downloads one video, runs in its own goroutine
func (m *Manager) run(it *Item, video *state.Video, conf *state.Config) {
	defer m.wg.Done()
	tag := shortName(it.URL)
	var pumps sync.WaitGroup
	pumps.Add(2)
	go func() { // progress texts of the downloader
		defer pumps.Done()
		var partial strings.Builder
		for msg := range conf.MsgCh {
			m.feed(tag, &partial, msg)
		}
	}()
	go func() {
		defer pumps.Done()
		for err := range conf.ErrCh {
			text := strings.TrimSpace(ansiRegex.ReplaceAllString(err.Error(), ""))
			if video.Cancelled() && (text == "aborting" || strings.HasPrefix(text, "Download Failed at line")) {
				continue // stopped by the user, the status says it
			}
			if text != "" {
				m.mu.Lock()
				m.logLocked(tag + ": " + text)
				m.mu.Unlock()
			}
		}
	}()
	if err := os.MkdirAll(conf.Wd, 0o777); err != nil {
		conf.ErrCh <- fmt.Errorf("download folder: %v", err)
		video.State.Fail, video.State.Error, video.State.ErrKind = true, err.Error(), state.ErrOther
	} else {
		config.GetPlaylist(video, conf)
		if !video.State.Complete && !video.Playlist.IsNil() && !video.Cancelled() {
			config.GetVideo(video, conf)
		}
	}
	close(conf.ErrCh)
	close(conf.MsgCh)
	pumps.Wait()
	m.finish(it, video)
}

// copies the progress of a video that is being downloaded
func (m *Manager) update(it *Item, v *state.Video) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if v.Playlist.Filename != "" {
		it.name = v.Playlist.Filename
	}
	switch v.State.Stage {
	case state.HTML:
		it.stage = "page"
	case state.PLAYLISTURL, state.PLAYLIST:
		it.stage = "playlist"
	case state.DOWNLOAD:
		it.stage = "download"
	case state.COMPLETE:
		it.stage = "complete"
	}
	it.percent = v.State.ProgressPercent
	it.speed, it.etaMin = v.State.DownloadSpeed, v.State.Eta
	it.segDone, it.segTotal, it.bytes = v.State.SegmentsDone, v.State.SegmentsTotal, v.State.Bytes
	it.offset = v.Offset
	if v.State.Error != "" {
		it.errKind, it.errText = v.State.ErrKind, v.State.Error
	}
}

// a video ended, either finished, failed or stopped
func (m *Manager) finish(it *Item, v *state.Video) {
	m.mu.Lock()
	defer m.mu.Unlock()
	stoppedByUser := v.Cancelled() // before the context is released below
	if it.cancel != nil {
		it.cancel()
		it.cancel = nil
	}
	it.speed, it.etaMin = 0, 0
	switch {
	case v.State.Complete:
		it.status, it.percent, it.stage = Done, 100, "complete"
		it.errKind, it.errText = "", ""
		m.logLocked(shortName(it.URL) + ": fertig")
	case stoppedByUser:
		it.status = Stopped
		it.offset = v.Offset
		it.errKind, it.errText = state.ErrAborted, ""
		m.logLocked(shortName(it.URL) + ": gestoppt")
	default:
		it.status = Failed
		it.offset = v.Offset
		if it.errText == "" {
			it.errKind, it.errText = state.ErrOther, "unbekannter Fehler"
		}
	}
	if it.removeWhenDone {
		for i, other := range m.items {
			if other == it {
				m.items = append(m.items[:i], m.items[i+1:]...)
				break
			}
		}
	}
	m.saveLocked()
	m.scheduleLocked()
}

// Close stops everything and waits until the videos ended
func (m *Manager) Close(timeout time.Duration) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	close(m.stopSaver)
	for _, it := range m.items {
		if it.cancel != nil {
			it.cancel()
		}
		if it.status == Queued {
			it.status = Stopped
		}
	}
	m.mu.Unlock()
	done := make(chan struct{})
	go func() { m.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(timeout):
	}
	m.mu.Lock()
	m.saveLocked()
	m.mu.Unlock()
}

// ---- settings ----

func (m *Manager) readyLocked() bool {
	return strings.TrimSpace(m.js.Header["Cookie"]) != "" && strings.TrimSpace(m.js.Header["User-Agent"]) != ""
}

func (m *Manager) parallelVideosLocked() int {
	n, err := strconv.Atoi(strings.TrimSpace(m.js.Options[OptionParallelVideos]))
	if err != nil || n < 1 {
		return DefaultParallelVideos
	}
	if n > MaxParallelVideos {
		return MaxParallelVideos
	}
	return n
}

func (m *Manager) settingsLocked() Settings {
	maxRes := 0
	if n, err := strconv.Atoi(strings.TrimSpace(m.js.Options[state.OptionMaxRes])); err == nil && n > 0 {
		maxRes = n
	}
	return Settings{
		Cookie:           m.js.Header["Cookie"],
		UserAgent:        m.js.Header["User-Agent"],
		MaxResolution:    maxRes,
		ParallelVideos:   m.parallelVideosLocked(),
		ParallelSegments: m.js.ParallelSegments(),
		Folder:           m.js.Options[OptionFolder],
	}
}

// SetSettings saves the settings. The number of parallel videos applies at once,
// everything else to videos started afterwards.
func (m *Manager) SetSettings(s Settings) error {
	if s.ParallelVideos < 1 || s.ParallelVideos > MaxParallelVideos {
		return fmt.Errorf("parallele Videos: 1 bis %d", MaxParallelVideos)
	}
	if s.ParallelSegments < 1 || s.ParallelSegments > state.MaxParallel {
		return fmt.Errorf("parallele Segmente: 1 bis %d", state.MaxParallel)
	}
	if s.MaxResolution < 0 {
		return errors.New("maximale Auflösung darf nicht negativ sein")
	}
	folder, err := filepath.Abs(strings.TrimSpace(s.Folder))
	if strings.TrimSpace(s.Folder) == "" || err != nil {
		return errors.New("Download-Ordner fehlt")
	}
	if err := os.MkdirAll(folder, 0o777); err != nil {
		return fmt.Errorf("Download-Ordner kann nicht angelegt werden: %w", err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureMaps()
	m.js.Header["Cookie"] = strings.TrimSpace(s.Cookie)
	m.js.Header["User-Agent"] = strings.TrimSpace(s.UserAgent)
	maxRes := ""
	if s.MaxResolution > 0 {
		maxRes = strconv.Itoa(s.MaxResolution)
	}
	m.js.Options[state.OptionMaxRes] = maxRes
	m.js.Options[state.OptionParallel] = strconv.Itoa(s.ParallelSegments)
	m.js.Options[OptionParallelVideos] = strconv.Itoa(s.ParallelVideos)
	m.js.Options[OptionFolder] = folder
	m.saveLocked()
	m.scheduleLocked() // a higher limit starts waiting videos
	return nil
}

// ---- view and log ----

// View returns the state for the interface, with log lines after logSince
func (m *Manager) View(logSince int) View {
	m.mu.Lock()
	defer m.mu.Unlock()
	v := View{Settings: m.settingsLocked(), Ready: m.readyLocked(), Items: make([]ItemView, 0, len(m.items)), LogNext: m.logCount}
	for _, it := range m.items {
		iv := ItemView{
			URL: it.URL, Name: it.name, Status: it.status, Stage: it.stage,
			Percent: float64(it.percent), Speed: float64(it.speed), EtaSec: float64(it.etaMin) * 60,
			SegDone: it.segDone, SegTotal: it.segTotal, Bytes: it.bytes, Offset: it.offset,
			ErrKind: it.errKind, Error: it.errText,
		}
		if iv.Name == "" {
			iv.Name = shortName(it.URL)
		}
		if it.status == Running {
			iv.Elapsed = time.Since(it.started).Seconds()
		}
		v.Summary.Total++
		switch it.status {
		case Idle:
			v.Summary.Idle++
		case Queued:
			v.Summary.Queued++
		case Running:
			v.Summary.Running++
			v.Summary.Speed += iv.Speed
		case Stopped:
			v.Summary.Stopped++
		case Done:
			v.Summary.Done++
		case Failed:
			v.Summary.Failed++
		}
		v.Items = append(v.Items, iv)
	}
	for _, l := range m.logLines {
		if l.N > logSince {
			v.Log = append(v.Log, l)
		}
	}
	return v
}

func (m *Manager) logf(format string, args ...any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.logLocked(fmt.Sprintf(format, args...))
}

func (m *Manager) logLocked(text string) {
	m.logCount++
	m.logLines = append(m.logLines, LogLine{N: m.logCount, Time: time.Now().Format("15:04:05"), Text: text})
	if len(m.logLines) > logLimit {
		m.logLines = append([]LogLine(nil), m.logLines[len(m.logLines)-logLimit:]...)
	}
}

// turns the terminal output of the downloader into log lines
func (m *Manager) feed(tag string, partial *strings.Builder, chunk string) {
	chunk = ansiRegex.ReplaceAllString(chunk, "")
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range chunk {
		switch r {
		case '\r':
			partial.Reset()
		case '\n':
			line := strings.TrimSpace(partial.String())
			partial.Reset()
			if line != "" && !strings.Contains(line, "Remaining:") { // the progress bar is shown in the table
				m.logLocked(tag + ": " + line)
			}
		default:
			partial.WriteRune(r)
		}
	}
}

// ---- helpers ----

func copyMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// a short readable name for a video link, e.g. "user/12345"
func shortName(link string) string {
	u, err := url.Parse(link)
	if err != nil {
		return link
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	for i, p := range parts {
		if p == "video" && i+1 < len(parts) {
			if i > 0 {
				return parts[i-1] + "/" + parts[i+1]
			}
			return parts[i+1]
		}
	}
	return path.Base(u.Path)
}

func (m *Manager) loadJson(data []byte) error {
	return json.Unmarshal(data, &m.js)
}
