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
