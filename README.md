Use `.\recu-windows-amd64.exe --help` for more information

Run with `.\recu-windows-amd64.exe`

First run will generate `config.json`, fill in urls to download and Cookie and User-Agent with header info using the network DevTools in Chrome
```Json
{
	"urls": [
		""
	],
	"header": {
		"Cookie": "",
		"User-Agent": ""
	}
}
```

Usage: `recurbate <json location> playlist/series <playlist.m3u8>`

`<json location>` is the location of the json

specifying `playlist` will cause the program to download only the .m3u8 file

specifying `series` will cause the program to download the videos serially instead of in parallel

specifying `playlist <playlist.m3u8>` will read the playlist from the location specified from `<playlist.m3u8>` and download that video
### Advanced Usage for v1.11.0
To specify a specific part of a video to download

example:
```JSON
{
	"urls": [
		["https://recu.me/video/xxxxxxx/play","55:00","1:10:00","1:30:00"]
	],
	"header": {
		"Cookie": "",
		"User-Agent": ""
	}
}
```
Where you specify the start, end and total length of the video

### Parallel segment downloads
`Options` in `config.json` accepts `"Parallel Segment Downloads"`, the number of video segments downloaded at the same time per video (default `4`, maximum `16`). Segments are always written to the file in order. Use `"1"` to download strictly one after the other.
```JSON
"options": {
	"Maximum Resolution (Height)": "",
	"Parallel Segment Downloads": "4"
}
```
