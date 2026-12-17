package fetch

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// Downloads started together never get the same file, and an existing file
// is never chosen.
func TestReserve(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.zip"), []byte("mine"), 0o644)
	var mu sync.Mutex
	got := map[string]bool{}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p, err := Reserve(dir, "a.zip")
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			if got[p] {
				t.Errorf("%s handed out twice", p)
			}
			got[p] = true
		}()
	}
	wg.Wait()
	if got[filepath.Join(dir, "a.zip")] {
		t.Fatal("an existing file was chosen")
	}
	for p := range got {
		Unreserve(p)
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("%s left behind", p)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "a.zip")); string(b) != "mine" {
		t.Fatal("the user's file changed")
	}
}

func TestReserveDoubleExtension(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "go.src.tar.gz"), nil, 0o644)
	p, err := Reserve(dir, "go.src.tar.gz")
	if err != nil || filepath.Base(p) != "go.src (2).tar.gz" {
		t.Fatalf("got %q, %v", p, err)
	}
}
