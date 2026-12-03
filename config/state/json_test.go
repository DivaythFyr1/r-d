package state

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSaveJsonReleasesMutexOnError(t *testing.T) {
	js := defaultJson()
	missing := filepath.Join(t.TempDir(), "does-not-exist")
	if err := js.SaveJson(missing, "c.json", false); err == nil {
		t.Fatal("expected write error")
	}
	if !JsonMutex.TryLock() {
		t.Fatal("JsonMutex still locked after failed SaveJson")
	}
	JsonMutex.Unlock()
}

func TestSaveJsonWritesFile(t *testing.T) {
	dir := t.TempDir()
	js := defaultJson()
	if err := js.SaveJson(dir, "c.json", false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "c.json")); err != nil {
		t.Fatal(err)
	}
}

func TestParseParallel(t *testing.T) {
	cases := map[string]int{"": defaultParallel, "abc": defaultParallel, "0": defaultParallel, "-3": defaultParallel,
		"1": 1, " 6 ": 6, "16": 16, "999": maxParallel}
	for in, want := range cases {
		js := Json{Options: map[string]string{optionParallel: in}}
		if got := js.parseParallel(); got != want {
			t.Errorf("%q: got %d, want %d", in, got, want)
		}
	}
	if got := (Json{}).parseParallel(); got != defaultParallel {
		t.Errorf("missing option: got %d", got)
	}
}
