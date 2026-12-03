package playlist

import "testing"

func TestCreateFilename(t *testing.T) {
	got, err := createFilename("https://cdn.example/hls/someuser/2024-01-02,13-45/playlist.m3u8")
	if err != nil || got != "CB_someuser_24-01-02_13-45" {
		t.Fatalf("got %q, %v", got, err)
	}
	for _, bad := range []string{"https://cdn.example/a", "https://cdn.example/hls/u/2024-01/playlist.m3u8"} {
		if _, err := createFilename(bad); err == nil {
			t.Errorf("expected error for %q", bad)
		}
	}
}

func TestAppendCheck(t *testing.T) {
	url := "https://h.example/p/seg.ts?uid=abcdefgh&expires=1700001234&request_id=wxyz1234"
	got, err := appendCheck(url)
	if err != nil || got != url+"&check=wxyzcdef1234" {
		t.Fatalf("got %q, %v", got, err)
	}
	for _, bad := range []string{
		"https://h/seg.ts",
		"https://h/seg.ts?uid=abc&expires=1700001234&request_id=wxyz1234",
		"https://h/seg.ts?uid=abcdefgh&expires=12&request_id=wxyz1234",
		"https://h/seg.ts?uid=abcdefgh&expires=1700001234&request_id=wx",
	} {
		if _, err := appendCheck(bad); err == nil {
			t.Errorf("expected error for %q", bad)
		}
	}
}

func TestNewDropsFirstAndLastSegment(t *testing.T) {
	m3u8 := "#EXTM3U\n" +
		"#EXTINF:2,\nhttps://h.example/p/1.ts?uid=abcdefgh&expires=1700001234&request_id=wxyz1234\n" +
		"#EXTINF:2,\nhttps://h.example/p/2.ts?uid=abcdefgh&expires=1700001234&request_id=wxyz1234\n" +
		"#EXTINF:2,\nhttps://h.example/p/3.ts?uid=abcdefgh&expires=1700001234&request_id=wxyz1234\n"
	errCh := make(chan error, 8)
	p, err := New(errCh, []byte(m3u8), "https://cdn.example/hls/u/2024-01-02,13-45/playlist.m3u8")
	if err != nil {
		t.Fatal(err)
	}
	if p.Len() != 1 || p.IsNil() {
		t.Fatalf("expected 1 segment, got %d", p.Len())
	}
	origin, err := p.PlaylistOrigin()
	if err != nil || origin != "h.example" {
		t.Errorf("origin %q, %v", origin, err)
	}
	if _, err := (&Playlist{}).PlaylistOrigin(); err == nil {
		t.Error("expected error for empty playlist")
	}
}
