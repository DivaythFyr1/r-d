package maintenance

import (
	"encoding/json"
	"fmt"
	"recurbate/tools"
	"strconv"
	"strings"
)

// parses a tag such as "v1.11.0" into its numeric parts
func parseVersion(tag string) ([]int, bool) {
	tag = strings.TrimPrefix(strings.TrimSpace(tag), "v")
	if tag == "" {
		return nil, false
	}
	parts := strings.Split(tag, ".")
	nums := make([]int, len(parts))
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil {
			return nil, false
		}
		nums[i] = n
	}
	return nums, true
}

// reports whether latest is a higher version than current, false if either can't be parsed
func isNewer(current, latest string) bool {
	cur, ok := parseVersion(current)
	if !ok {
		return false
	}
	lat, ok := parseVersion(latest)
	if !ok {
		return false
	}
	for i := 0; i < len(cur) || i < len(lat); i++ {
		var c, l int
		if i < len(cur) {
			c = cur[i]
		}
		if i < len(lat) {
			l = lat[i]
		}
		if l != c {
			return l > c
		}
	}
	return false
}

// Check for update
func CheckUpdate(currentTag string) (err error) {
	respJson, status, err := tools.Request("https://api.github.com/repos/baconator696/Recu-Download/releases/latest", 2, nil, nil, "GET")
	if err != nil {
		return
	} else if status != 200 {
		return fmt.Errorf("status: %d, %s", status, string(respJson))
	}
	var resp struct {
		Prerelease bool   `json:"prerelease"`
		TagName    string `json:"tag_name"`
		HtmlUrl    string `json:"html_url"`
		Body       string `json:"body"`
	}
	err = json.Unmarshal(respJson, &resp)
	if err != nil {
		return
	}
	if resp.Prerelease || !isNewer(currentTag, resp.TagName) {
		return nil
	}
	newTag := strings.TrimPrefix(resp.TagName, "v")
	fmt.Printf("New Update Available: v%s\n", newTag)
	fmt.Printf("%s\n%s\n", resp.HtmlUrl, tools.ANSIColor(resp.Body, 2))
	return nil
}
