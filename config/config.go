package config

import (
	"fmt"
	"recurbate/config/state"
	"recurbate/recu"
	"time"
)

// records a failure on the video and reports it to the error channel
func fail(conf *state.Config, video *state.Video, kind string, short string, long error) {
	video.State.Error, video.State.ErrKind = short, kind
	conf.ErrCh <- long
	conf.Notify(video)
}

// Gets Playlist
func GetPlaylist(video *state.Video, conf *state.Config) {
	if video.State.Complete { // url already downloaded
		return
	}
	if video.Cancelled() {
		return
	}
	video.State.Error, video.State.ErrKind = "", ""
	errT, err := recu.Parse(video, conf)
	if err != nil {
		if video.Cancelled() {
			video.State.Error, video.State.ErrKind = "aborting", state.ErrAborted
			conf.Notify(video)
			return
		}
		switch errT {
		case recu.CLOUDFLARE:
			fail(conf, video, state.ErrCloudflare, "Cloudflare blocked", fmt.Errorf("%s\nCloudflare Blocked: Failed on url: %v", err.Error(), video.Url))
		case recu.COOKIE:
			fail(conf, video, state.ErrLogin, "Please log in", fmt.Errorf("Please Log in: Failed on url: %s", video.Url))
		case recu.WAIT:
			fail(conf, video, state.ErrLimit, "Daily view limit used", fmt.Errorf("Daily View Used: Failed on url: %s", video.Url))
		case recu.OTHER:
			fail(conf, video, state.ErrOther, err.Error(), fmt.Errorf("Error: %s\nFailed on url: %s", err.Error(), video.Url))
		}
		return
	}
	// the page reported a state without an error (login needed, limit reached)
	switch errT {
	case recu.COOKIE:
		fail(conf, video, state.ErrLogin, "Please log in", fmt.Errorf("Please Log in: Failed on url: %s", video.Url))
	case recu.WAIT:
		fail(conf, video, state.ErrLimit, "Daily view limit used", fmt.Errorf("Daily View Used: Failed on url: %s", video.Url))
	}
}

// Saves video to working directory
func GetVideo(video *state.Video, conf *state.Config) {
	if video.Cancelled() { // not started yet, keep it as it is
		return
	}
	// download and mux playlist
	err := recu.Mux(video, conf)
	if err == nil {
		conf.MsgCh <- fmt.Sprintf("\nCompleted: %v:%v\n", video.Playlist.Filename, video.Url)
		conf.Notify(video)
	} else {
		if !video.Cancelled() {
			time.Sleep(time.Second)
		}
		video.State.Fail = true
		if video.Cancelled() {
			video.State.Error, video.State.ErrKind = "aborting", state.ErrAborted
		} else {
			video.State.Error, video.State.ErrKind = err.Error(), state.ErrOther
		}
		conf.ErrCh <- fmt.Errorf("\n%v", err)
		conf.ErrCh <- fmt.Errorf("Download Failed at line: %v", video.Offset)
		conf.Notify(video)
	}
}
