package tools

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"time"
)

// sharedTransport is reused by every request so TCP/TLS connections are
// kept alive instead of being re-established for each segment.
var sharedTransport = &http.Transport{
	Proxy:                 http.ProxyFromEnvironment,
	MaxIdleConns:          32,
	MaxIdleConnsPerHost:   8,
	IdleConnTimeout:       90 * time.Second,
	TLSHandshakeTimeout:   10 * time.Second,
	ExpectContinueTimeout: time.Second,
	ForceAttemptHTTP2:     true,
}

// Returns the raw data from the URL, the request is interrupted when the program is aborted
func Request(url string, timeout int, header map[string]string, body []byte, Type string) (data []byte, statusCode int, err error) {
	return RequestContext(AbortContext(), url, timeout, header, body, Type)
}

// Same as Request, additionally the request is interrupted when ctx is cancelled
func RequestContext(ctx context.Context, url string, timeout int, header map[string]string, body []byte, Type string) (data []byte, statusCode int, err error) {
	req, err := http.NewRequestWithContext(ctx, Type, url, bytes.NewReader(body))
	if err != nil {
		err = fmt.Errorf("http.NewRequest: %w", err)
		return
	}
	for key, value := range header {
		req.Header.Set(key, value)
	}
	client := &http.Client{
		Transport: sharedTransport,
		Timeout:   time.Duration(timeout) * time.Second,
	}
	resp, err := client.Do(req)
	if err != nil {
		err = fmt.Errorf("client.Do: %w", err)
		return
	}
	statusCode = resp.StatusCode
	defer resp.Body.Close()
	data, err = io.ReadAll(resp.Body)
	if err != nil {
		err = fmt.Errorf("io.ReadAll: %w", err)
	}
	return
}
func RequestRetry(url string, retry int, retryState chan error,
	successStatusCode []int, timeoutFailIncreaseInterval int, failSleepTime time.Duration,
	timeout int, header map[string]string, body []byte, Type string) (data []byte, statusCode int, err error,
) {
	return RequestRetryContext(AbortContext(), url, retry, retryState, successStatusCode,
		timeoutFailIncreaseInterval, failSleepTime, timeout, header, body, Type)
}

// Same as RequestRetry, additionally stops as soon as ctx is cancelled
func RequestRetryContext(ctx context.Context, url string, retry int, retryState chan error,
	successStatusCode []int, timeoutFailIncreaseInterval int, failSleepTime time.Duration,
	timeout int, header map[string]string, body []byte, Type string) (data []byte, statusCode int, err error,
) {
	retry_count := 0
outerLoop:
	for {
		data, statusCode, err = RequestContext(ctx, url, timeout, header, body, Type)
		if err == nil {
			for _, successStatusCode := range successStatusCode {
				if successStatusCode == statusCode {
					break outerLoop
				}
			}
		}
		if err == nil {
			err = fmt.Errorf("%s, status code: %d", ANSIColor(ShortenString(string(data), 100), 2), statusCode)
			retryState <- err
		}

		if retry_count > retry || ctx.Err() != nil {
			return
		}
		retry_count++
		timeout += timeoutFailIncreaseInterval
		time.Sleep(failSleepTime)
	}
	return
}
