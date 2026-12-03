package recu

import (
	"fmt"
	"os"
	"path/filepath"
	"recurbate/config/state"
	"recurbate/tools"
	"recurbate/tools/avgBuffer"
	"time"
)

// Muxes the transport streams and saves it to a file
func Mux(video *state.Video, conf *state.Config) (err error) {
	video.State.Stage = state.DOWNLOAD
	var data []byte
	var file *os.File
	avgdur := avgBuffer.New(25)
	avgsize := avgBuffer.New(25)
	if tools.Abort {
		return fmt.Errorf("aborting")
	}
	if video.Section[0] > 100 || video.Section[1] <= video.Section[0] {
		return fmt.Errorf("duration format error")
	}
	if video.Section[0] < 0 {
		video.Section[0] = 0
	}
	if video.Section[1] > 100 {
		video.Section[1] = 100
	}
	tsPath := func(name string) string {
		return filepath.Join(conf.Wd, name+".ts")
	}
	// checks if continuation of previous run
	if video.ImportedOffset {
		file, err = os.OpenFile(tsPath(video.Playlist.Filename), os.O_APPEND|os.O_WRONLY, 0666)
		if err != nil {
			conf.ErrCh <- fmt.Errorf("original file not found, creating new one: %v", err)
		}
	}
	// creates file
	if file == nil {
		// checks for filename collisions
		video.Playlist.Filename = uniqueFilename(video.Playlist.Filename, func(name string) bool {
			_, err := os.Stat(tsPath(name))
			return err == nil
		})
		file, err = os.OpenFile(tsPath(video.Playlist.Filename), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0666)
		if err != nil {
			return fmt.Errorf("can not create file: %v", err)
		}
	}
	defer file.Close()
	// muxing loop //
	if !video.ImportedOffset {
		video.Offset = int(float32(video.Playlist.Len()) * video.Section[0] / 100)
	}
	endIndex := int(float32(video.Playlist.Len()) * video.Section[1] / 100)
	startOffset := video.Offset
	refTotalInScope := endIndex - startOffset
	for i, tsLink := range video.Playlist.List[startOffset:endIndex] {
		video.Offset = i + startOffset
		if tools.Abort {
			return fmt.Errorf("aborting")
		}
		startTime := time.Now()
		err := muxDownloadLoop(&data, tsLink, video.Header, 10, 5, conf.ErrCh)
		if err != nil {
			return fmt.Errorf("error: %v\nFailed at %.2f%%", tools.ANSIColor(err, 2), float32(video.Offset)/float32(video.Playlist.Len())*100)
		}
		endDur := float32(time.Since(startTime).Minutes())
		_, err = file.Write(data)
		if err != nil {
			return fmt.Errorf("can not write file: %v", err)
		}
		// Calculate User Interface Timings
		avgsize.Add(float32(len(data)))
		avgdur.Add(endDur)
		getavgdur := avgdur.Average()
		video.State.DownloadSpeed = avgsize.Average() / (getavgdur * 60)
		video.State.Eta = getavgdur * float32(refTotalInScope-i)
		video.State.ProgressPercent = float32(i) / float32(refTotalInScope) * 100
		conf.MsgCh <- fmt.Sprintf("\n\033[A\033[2KDownloading: %s\tRemaining: %s\t%s",
			tools.ANSIColor(fmt.Sprintf("%.1f%%", video.State.ProgressPercent), 33),
			tools.FormatMinutes(video.State.Eta),
			tools.FormatBytesPerSecond(video.State.DownloadSpeed),
		)
	}
	video.State.Stage = state.COMPLETE
	video.State.Complete = true
	return nil
}

// returns name if no file with that name exists, otherwise the first free "name(n)"
func uniqueFilename(name string, exists func(string) bool) string {
	if !exists(name) {
		return name
	}
	for i := 1; ; i++ {
		candidate := fmt.Sprintf("%s(%d)", name, i)
		if !exists(candidate) {
			return candidate
		}
	}
}

const (
	// how many consecutive 429 responses are tolerated for one segment
	maxRateLimitRetries = 30
	maxRateLimitSleep   = 5 * time.Second
)

// sleep durations, variables so tests can shorten them
var (
	rateLimitSleep = 100 * time.Millisecond
	retrySleep     = time.Second
)

// download retry loop for Mux()
func muxDownloadLoop(data *[]byte, url string, header map[string]string, timeout, maxRetry int, errCh chan error) (err error) {
	retry := 0
	rateLimited := 0
	for {
		if tools.Abort {
			return fmt.Errorf("aborting")
		}
		var status int
		*data, status, err = tools.Request(url, timeout, header, nil, "GET")
		if err == nil && status == 200 {
			break
		}
		if err == nil && status == 429 {
			rateLimited++
			if rateLimited > maxRateLimitRetries {
				return fmt.Errorf("rate limited (status code 429) %d times in a row", rateLimited)
			}
			// linear backoff, capped
			sleep := time.Duration(rateLimited) * rateLimitSleep
			if sleep > maxRateLimitSleep {
				sleep = maxRateLimitSleep
			}
			time.Sleep(sleep)
			continue
		}
		if status == 410 {
			errCh <- fmt.Errorf("\nDownload Expired")
			retry = maxRetry
		}
		retry++
		if err == nil {
			err = fmt.Errorf("status Code: %d, %s ", status, string(*data))
		} else {
			timeout += 30
		}
		if retry > maxRetry {
			return
		}
		errCh <- fmt.Errorf("\nError: %v, Retrying...", tools.ShortenString(err, 40))
		time.Sleep(retrySleep)
	}
	return
}
