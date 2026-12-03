package state

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"recurbate/tools"
	"strconv"
	"strings"
	"sync"
)

var (
	JsonMutex sync.Mutex
)

type Json struct {
	Urls    []any             `json:"urls"`
	Header  map[string]string `json:"header"`
	Options map[string]string `json:"options"`
}

// Returns default templet
func defaultJson() Json {
	var jsonTemplet Json
	jsonTemplet.Header = map[string]string{
		"Cookie":     "",
		"User-Agent": "",
	}
	jsonTemplet.Urls = []any{""}
	jsonTemplet.Options = map[string]string{
		OptionMaxRes:   "",
		OptionParallel: strconv.Itoa(DefaultParallel),
	}
	return jsonTemplet
}

// DefaultJson returns the template of a new config
func DefaultJson() Json {
	return defaultJson()
}

// Saves Json
func (self *Json) SaveJson(wd string, jsonFilename string, disableMutex bool) (err error) {
	if !disableMutex {
		JsonMutex.Lock()
		defer JsonMutex.Unlock()
	}
	var jsonData []byte
	jsonData, err = json.MarshalIndent(self, "", "\t")
	if err != nil {
		return fmt.Errorf("error: Parsing Json: %w", err)
	}
	path := jsonFilename
	if !filepath.IsAbs(path) {
		path = filepath.Join(wd, path)
	}
	err = os.WriteFile(path, jsonData, 0666)
	if err != nil {
		err = fmt.Errorf("error: Saving Json: %w", err)
		return
	}
	return
}

func (self *Json) isEmptyJson() bool {
	return (len(self.Urls) < 1 || self.Urls[0] == "" || self.Header["Cookie"] == "" || self.Header["User-Agent"] == "")

}

// keys of Json.Options
const (
	OptionMaxRes = "Maximum Resolution (Height)"
	// OptionParallel is the number of segments of one video downloaded at the same time
	OptionParallel  = "Parallel Segment Downloads"
	DefaultParallel = 4
	MaxParallel     = 16
)

// parse the number of segments downloaded at the same time, 1 downloads sequentially
func (self Json) parseParallel() int {
	i, err := strconv.Atoi(strings.TrimSpace(self.Options[OptionParallel]))
	if err != nil || i < 1 {
		return DefaultParallel
	}
	if i > MaxParallel {
		return MaxParallel
	}
	return i
}

// ParallelSegments is the number of segments downloaded at the same time per video
func (self Json) ParallelSegments() int { return self.parseParallel() }

// MaxResolution is the maximum video height to download
func (self Json) MaxResolution() int { return self.parseMaxRes() }

// parse maximum resolution from json to an integer
func (self Json) parseMaxRes() int {
	maxResString := self.Options[OptionMaxRes]
	i, err := strconv.Atoi(maxResString)
	if err != nil {
		i = 6969
	}
	return i
}

// CollectLinks downloads the page at url (a profile page) and returns the video links found on it
func (self Json) CollectLinks(url string) (links []string, err error) {
	resp, code, err := tools.Request(url, 10, tools.FormatedHeader(self.Header, "", tools.HTML_HEADER, nil), nil, "GET")
	if code != 200 || err != nil {
		if err == nil {
			err = fmt.Errorf("response: %s, status code: %d, cloudflare blocked", tools.ANSIColor(string(resp), 2), code)
		}
		return
	}
	urlSplit := strings.Split(url, "/")
	if len(urlSplit) < 5 {
		return nil, fmt.Errorf("not a profile url: %s", url)
	}
	name := urlSplit[4]
	prefix := strings.Join(urlSplit[:3], "/")
	lines := strings.Split(string(resp), "\n")
	for _, v := range lines {
		code, err := tools.SearchString(v, fmt.Sprintf(`href="/%s/video/`, name), `/play"`)
		if err != nil {
			continue
		}
		links = append(links, fmt.Sprintf("%s/%s/video/%s/play", prefix, name, code))
	}
	return links, nil
}

// Parse Urls from HTML    // CLI ONLY
func (self Json) ParseHtml(url string, wd string, jsonFilename string) (err error) {
	fmt.Println("Downloading HTML")
	links, err := self.CollectLinks(url)
	if err != nil {
		return
	}
	fmt.Println("Searching for Links")
	urls := self.Urls
	for _, link := range links {
		urls = append(urls, link)
	}
	self.Urls = urls
	err = self.SaveJson(wd, jsonFilename, true)
	return
}
