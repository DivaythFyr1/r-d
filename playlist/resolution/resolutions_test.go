package resolution

import "testing"

func TestMax(t *testing.T) {
	raw := "#EXTM3U\n" +
		"#EXT-X-STREAM-INF:BANDWIDTH=1,RESOLUTION=640x360\n360.m3u8\n" +
		"#EXT-X-STREAM-INF:BANDWIDTH=2,RESOLUTION=1280x720\n720.m3u8\n" +
		"#EXT-X-STREAM-INF:BANDWIDTH=3,RESOLUTION=1920x1080\n1080.m3u8\n"
	p, err := New(raw, "https://h/")
	if err != nil {
		t.Fatal(err)
	}
	for maxRes, want := range map[int]string{6969: "https://h/1080.m3u8", 720: "https://h/720.m3u8", 800: "https://h/720.m3u8", 100: "https://h/360.m3u8"} {
		if got := p.Max(maxRes); got != want {
			t.Errorf("Max(%d) = %q, want %q", maxRes, got, want)
		}
	}
}

func TestNewHandlesTrailingAttributesAndCRLF(t *testing.T) {
	raw := "#EXTM3U\r\n#EXT-X-STREAM-INF:RESOLUTION=1280x720,FRAME-RATE=30\r\n720.m3u8\r\n#EXT-X-STREAM-INF:RESOLUTION=640x360\r\n360.m3u8\r\n"
	p, err := New(raw, "https://h/")
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Max(6969); got != "https://h/720.m3u8" {
		t.Errorf("got %q", got)
	}
	if got := p.Max(360); got != "https://h/360.m3u8" {
		t.Errorf("got %q", got)
	}
}
