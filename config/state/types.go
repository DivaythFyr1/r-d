package state

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"recurbate/playlist"
	"recurbate/tools"
)

type Config struct {
	Wd           string
	JsonFilename string
	Json_ref     Json
	Videos       VideoSlice
	maxRes       int
	Workers      int // segments downloaded at the same time per video
	ErrCh        chan error
	MsgCh        chan string
	// OnUpdate, if set, is called whenever a video's progress or state changed.
	// It is called from the goroutine downloading that video, so it must be
	// safe for concurrent use and fast.
	OnUpdate func(v *Video)
}

// Notify tells OnUpdate (if any) that v changed
func (self *Config) Notify(v *Video) {
	if self.OnUpdate != nil {
		self.OnUpdate(v)
	}
}

type Video struct {
	Url            string
	Header         map[string]string
	Section        [2]float32
	section_ref    []any
	Offset         int
	ImportedOffset bool
	State          state
	Playlist       playlist.Playlist
	MaxRes         int
	// Ctx, if set, stops the download of this video only when cancelled.
	// Without it the video follows the program wide abort (tools.AbortContext).
	Ctx context.Context
}

// Context returns the context that stops this video
func (self *Video) Context() context.Context {
	if self.Ctx != nil {
		return self.Ctx
	}
	return tools.AbortContext()
}

// Cancelled reports whether this video was asked to stop
func (self *Video) Cancelled() bool {
	return self.Context().Err() != nil
}

// SectionRef returns the section as given in the json ({start, end, length}), nil for the whole video
func (self *Video) SectionRef() []any {
	return self.section_ref
}

type state struct {
	Stage           stage
	DownloadSpeed   float32
	Eta             float32
	ProgressPercent float32
	Complete        bool
	Fail            bool
	SegmentsDone    int    // segments written in this run
	SegmentsTotal   int    // segments to write in this run
	Bytes           int64  // bytes written in this run
	Error           string // last error, empty if none
	ErrKind         string // one of the ErrKind constants, empty if none
}

// kinds of failures, see state.Error
const (
	ErrLogin      = "login"      // not logged in, cookie expired
	ErrLimit      = "limit"      // daily view limit used
	ErrCloudflare = "cloudflare" // blocked by cloudflare
	ErrAborted    = "aborted"    // stopped by the user
	ErrOther      = "other"
)

type stage int

const (
	None stage = iota
	HTML
	PLAYLISTURL
	PLAYLIST
	DOWNLOAD
	COMPLETE
)

func New(workingDir string, jsonFilename string) (conf Config, err error) {
	var jsonConfig Json
	_, err = os.Stat(jsonFilename)
	if err != nil {
		jsonConfig = defaultJson()
		err = jsonConfig.SaveJson(workingDir, jsonFilename, false)
		if err != nil {
			return
		}
	} else {
		jsonData, err := os.ReadFile(jsonFilename)
		if err != nil {
			err = fmt.Errorf("error reading json file %s: %v", jsonFilename, err)
			return conf, err
		}
		err = json.Unmarshal(jsonData, &jsonConfig)
		if err != nil {
			err = fmt.Errorf("error: parsing json: %v", err)
			return conf, err
		}
	}
	if jsonConfig.isEmptyJson() {
		fmt.Printf("Please fill in the %v with the \n\tURLs to Download\n\tCookies\n\tUser-Agent\n", jsonFilename)
		os.Exit(0)
	}
	return FromJson(workingDir, jsonFilename, jsonConfig)
}

// FromJson creates the config from an already loaded json. jsonFilename is where
// progress is saved, relative to workingDir unless it is an absolute path.
func FromJson(workingDir string, jsonFilename string, jsonConfig Json) (conf Config, err error) {
	conf.JsonFilename = jsonFilename
	conf.Json_ref = jsonConfig
	conf.Wd = workingDir
	conf.maxRes = jsonConfig.parseMaxRes()
	conf.Workers = jsonConfig.parseParallel()
	conf.ErrCh = make(chan error)
	conf.MsgCh = make(chan string)
	for _, urlObject := range jsonConfig.Urls {
		var v Video
		v, err = NewVideo(urlObject, jsonConfig.Header, conf.maxRes)
		if err != nil {
			return
		}
		conf.Videos = append(conf.Videos, v)
	}
	return
}

// NewVideo creates a video from one entry of the json's "urls"
func NewVideo(urlObject any, header map[string]string, maxRes int) (v Video, err error) {
	v.Url, v.Section, v.section_ref, v.Offset, err, v.State.Stage = parseUrl(urlObject)
	if err != nil {
		return
	}
	if v.Offset > 0 {
		v.ImportedOffset = true
	} else {
		v.Offset = 0
	}
	if v.State.Stage == COMPLETE {
		v.State.Complete = true
	}
	v.Header = header
	v.MaxRes = maxRes
	return
}

// JsonEntry returns the entry for the json's "urls" describing a video's progress
func JsonEntry(url string, sectionRef []any, complete, fail bool, offset int) any {
	if sectionRef == nil {
		switch {
		case complete:
			return []any{url, "COMPLETE"}
		case fail:
			return []any{url, offset}
		}
		return url
	}
	switch {
	case complete:
		return []any{url, sectionRef[0], sectionRef[1], sectionRef[2], "COMPLETE"}
	case fail:
		return []any{url, sectionRef[0], sectionRef[1], sectionRef[2], offset}
	}
	return []any{url, sectionRef[0], sectionRef[1], sectionRef[2]}
}

// converts a number from a json (float64) or from memory (int, float32) to an int
func toInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case float64:
		return int(n)
	case float32:
		return int(n)
	}
	panic(fmt.Sprintf("%v is not a number", v))
}

// create json object from config object
func (self *Config) CreateJson(disableMutex bool) (js Json) {
	if !disableMutex {
		JsonMutex.Lock()
	}
	js.Header = self.Json_ref.Header
	js.Options = self.Json_ref.Options
	urls := make([]any, 0)
	for _, video := range self.Videos {
		urls = append(urls, JsonEntry(video.Url, video.section_ref, video.State.Complete, video.State.Fail, video.Offset))
	}
	if !disableMutex {
		JsonMutex.Unlock()
	}
	js.Urls = urls

	return
}

// Parse URL object from json
func parseUrl(urlObject any) (urlString string, section [2]float32, section_ref []any, offset int, err error, stage stage) {
	defer func() {
		r := recover()
		if r != nil {
			err = fmt.Errorf("GetVideo: urls are in wrong format, error: %v", r)
		}
	}()
	section = [2]float32{0, 100}
	switch urlObjectT := urlObject.(type) {
	case string:
		urlString = urlObjectT
	case []any:
		switch len(urlObjectT) {
		case 1:
			urlString = urlObjectT[0].(string)
		case 2:
			urlString = urlObjectT[0].(string)
			str, ok := urlObjectT[1].(string)
			if ok {
				if str == "COMPLETE" {
					stage = COMPLETE
				}
			} else {
				offset = toInt(urlObjectT[1])
			}
		case 4:
			urlString = urlObjectT[0].(string)
			section_ref = urlObjectT[1:]
			section = tools.PercentPrase(section_ref)
		case 5:
			urlString = urlObjectT[0].(string)
			section_ref = urlObjectT[1:4]
			section = tools.PercentPrase(section_ref)
			str, ok := urlObjectT[4].(string)
			if ok {
				if str == "COMPLETE" {
					stage = COMPLETE
				}
			} else {
				offset = toInt(urlObjectT[4])
			}

		default:
			err = fmt.Errorf("incorrect length of url array")
		}
	default:
		err = fmt.Errorf("url is incorrect type")
	}
	return
}

type VideoSlice []Video

func (p VideoSlice) Len() int {
	return len(p)
}
func (p VideoSlice) Less(prior, latter int) bool {
	return len(p[prior].Playlist.List) < len(p[latter].Playlist.List)
}
func (p VideoSlice) Swap(i, j int) {
	p[i], p[j] = p[j], p[i]
}
