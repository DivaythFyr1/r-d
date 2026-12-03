package recu

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"recurbate/config/state"
	"recurbate/tools"
	"recurbate/tools/avgBuffer"
	"sync"
	"time"
)

type segmentResult struct {
	data []byte
	err  error
}

// Muxes the transport streams and saves it to a file.
// Up to conf.Workers segments are downloaded at the same time, they are
// always written to the file in playlist order.
func Mux(video *state.Video, conf *state.Config) (err error) {
	video.State.Stage = state.DOWNLOAD
	video.State.Error, video.State.ErrKind = "", ""
	var file *os.File
	avgdur := avgBuffer.New(25)
	avgsize := avgBuffer.New(25)
	parent := video.Context()
	if parent.Err() != nil {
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
	if startOffset >= endIndex { // nothing left to download
		video.State.Stage = state.COMPLETE
		video.State.Complete = true
		conf.Notify(video)
		return nil
	}
	segments := video.Playlist.List[startOffset:endIndex]
	total := len(segments)
	workers := conf.Workers
	if workers < 1 {
		workers = 1
	}
	video.State.SegmentsDone, video.State.SegmentsTotal, video.State.Bytes = 0, total, 0
	conf.Notify(video)

	// Segments are fetched by up to `workers` goroutines. The producer hands out
	// one result channel per segment in playlist order, so the loop below can
	// write them in order, and the buffered `pending` channel limits how far the
	// downloads may run ahead of the file (and therefore the memory used).
	ctx, cancel := context.WithCancel(parent)
	pending := make(chan chan segmentResult, workers*2)
	producerDone := make(chan struct{})
	go func() {
		var wg sync.WaitGroup
		defer close(producerDone)
		defer wg.Wait()
		defer close(pending)
		sem := make(chan struct{}, workers)
		for _, link := range segments {
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			res := make(chan segmentResult, 1)
			select {
			case pending <- res:
			case <-ctx.Done():
				<-sem
				return
			}
			wg.Add(1)
			go func(link string) {
				defer wg.Done()
				defer func() { <-sem }()
				data, err := muxDownloadLoop(ctx, link, video.Header, 10, 5, conf.ErrCh)
				res <- segmentResult{data, err}
			}(link)
		}
	}()
	// stops all downloads still running and waits for them before returning
	defer func() {
		cancel()
		<-producerDone
	}()

	lastWrite := time.Now()
	i := 0
	for res := range pending {
		video.Offset = i + startOffset
		result := <-res
		if parent.Err() != nil {
			return fmt.Errorf("aborting")
		}
		if result.err != nil {
			return fmt.Errorf("error: %v\nFailed at %.2f%%", tools.ANSIColor(result.err, 2), float32(video.Offset)/float32(video.Playlist.Len())*100)
		}
		_, err = file.Write(result.data)
		if err != nil {
			return fmt.Errorf("can not write file: %v", err)
		}
		video.Offset = startOffset + i + 1 // next segment to write, what a resume starts at
		// Calculate User Interface Timings, the time between two written
		// segments is what matters with parallel downloads
		now := time.Now()
		endDur := float32(now.Sub(lastWrite).Minutes())
		lastWrite = now
		avgsize.Add(float32(len(result.data)))
		avgdur.Add(endDur)
		getavgdur := avgdur.Average()
		video.State.DownloadSpeed = avgsize.Average() / (getavgdur * 60)
		video.State.Eta = getavgdur * float32(total-i-1)
		video.State.ProgressPercent = float32(i+1) / float32(total) * 100
		video.State.SegmentsDone = i + 1
		video.State.Bytes += int64(len(result.data))
		conf.Notify(video)
		conf.MsgCh <- fmt.Sprintf("\n\033[A\033[2KDownloading: %s\tRemaining: %s\t%s",
			tools.ANSIColor(fmt.Sprintf("%.1f%%", video.State.ProgressPercent), 33),
			tools.FormatMinutes(video.State.Eta),
			tools.FormatBytesPerSecond(video.State.DownloadSpeed),
		)
		i++
	}
	video.State.Stage = state.COMPLETE
	video.State.Complete = true
	conf.Notify(video)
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

// sleep durations, variables so tests can shorten them
var (
	rateLimitSleep = 100 * time.Millisecond
	retrySleep     = time.Second
)

// sleeps for d, returns false if ctx was cancelled meanwhile
func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// download retry loop for Mux()
func muxDownloadLoop(ctx context.Context, url string, header map[string]string, timeout, maxRetry int, errCh chan error) (data []byte, err error) {
	retry := 0
	for {
		var status int
		data, status, err = tools.RequestContext(ctx, url, timeout, header, nil, "GET")
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err == nil && status == 200 {
			return data, nil
		}
		if status == 429 {
			if !sleepCtx(ctx, rateLimitSleep) {
				return nil, ctx.Err()
			}
			continue
		}
		if status == 410 {
			errCh <- fmt.Errorf("\nDownload Expired")
			retry = maxRetry
		}
		retry++
		if err == nil {
			err = fmt.Errorf("status Code: %d, %s ", status, string(data))
		} else {
			timeout += 30
		}
		if retry > maxRetry {
			return nil, err
		}
		errCh <- fmt.Errorf("\nError: %v, Retrying...", tools.ShortenString(err, 40))
		if !sleepCtx(ctx, retrySleep) {
			return nil, ctx.Err()
		}
	}
}
