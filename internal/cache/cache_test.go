package cache

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenRequiresDirectory(t *testing.T) {
	if _, err := Open(""); err == nil {
		t.Fatal("expected an error for an empty directory")
	}
	if _, err := Open("   "); err == nil {
		t.Fatal("expected an error for a blank directory")
	}
}

func TestOpenCreatesNestedDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "cache")
	opened, err := Open(dir)
	if err != nil {
		t.Fatalf("open cache: %v", err)
	}
	if opened.Dir() != dir {
		t.Fatalf("unexpected dir %q", opened.Dir())
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		t.Fatalf("expected cache directory to exist: %v", err)
	}
}

func TestPutGetRoundTrip(t *testing.T) {
	opened, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open cache: %v", err)
	}
	key := Key("namespace", `{"model":"m"}`)
	value := []byte(`{"text":"cached"}`)

	if _, found, err := opened.Get(key); err != nil || found {
		t.Fatalf("expected miss, got found=%v err=%v", found, err)
	}
	if err := opened.Put(key, value); err != nil {
		t.Fatalf("put: %v", err)
	}
	loaded, found, err := opened.Get(key)
	if err != nil || !found {
		t.Fatalf("expected hit, got found=%v err=%v", found, err)
	}
	if string(loaded) != string(value) {
		t.Fatalf("unexpected value %q", loaded)
	}

	entries, err := os.ReadDir(opened.Dir())
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != key+".json" {
		t.Fatalf("unexpected cache entries %v", entries)
	}
}

func TestPutOverwritesExistingEntry(t *testing.T) {
	opened, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open cache: %v", err)
	}
	key := Key("overwrite")
	if err := opened.Put(key, []byte("first")); err != nil {
		t.Fatalf("first put: %v", err)
	}
	if err := opened.Put(key, []byte("second")); err != nil {
		t.Fatalf("second put: %v", err)
	}
	loaded, found, err := opened.Get(key)
	if err != nil || !found || string(loaded) != "second" {
		t.Fatalf("unexpected value %q found=%v err=%v", loaded, found, err)
	}
	entries, err := os.ReadDir(opened.Dir())
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected temp files to be cleaned up, got %d entries", len(entries))
	}
}

func TestKeyIsStableAndCollisionResistant(t *testing.T) {
	first := Key("namespace", "payload")
	second := Key("namespace", "payload")
	if first != second {
		t.Fatalf("key not stable: %q vs %q", first, second)
	}
	if len(first) != 64 {
		t.Fatalf("expected 64 hex chars, got %d", len(first))
	}
	if _, err := hex.DecodeString(first); err != nil {
		t.Fatalf("key is not hex: %v", err)
	}
	if first == Key("namespace", "different") {
		t.Fatal("expected different payloads to hash differently")
	}
	if first == Key("other", "payload") {
		t.Fatal("expected different namespaces to hash differently")
	}
	if Key("a", "bc") == Key("ab", "c") {
		t.Fatal("expected part boundaries to be hashed")
	}
	if Key("a\x00b") == Key("a", "b") {
		t.Fatal("expected separator bytes not to collide with parts")
	}
}

func TestInvalidKeysAreRejected(t *testing.T) {
	opened, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open cache: %v", err)
	}
	for _, key := range []string{"", "../escape", "short", strings.Repeat("z", 64), strings.Repeat("a", 63)} {
		if _, _, err := opened.Get(key); err == nil {
			t.Errorf("expected Get(%q) to fail", key)
		}
		if err := opened.Put(key, []byte("x")); err == nil {
			t.Errorf("expected Put(%q) to fail", key)
		}
	}
	entries, err := os.ReadDir(opened.Dir())
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected no files written, got %d", len(entries))
	}
}

func TestArbitraryBytesRoundTrip(t *testing.T) {
	opened, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open cache: %v", err)
	}
	key := Key("binary")
	payload := []byte{0x00, 0xff, 0x10, 'x'}
	if err := opened.Put(key, payload); err != nil {
		t.Fatalf("put: %v", err)
	}
	loaded, found, err := opened.Get(key)
	if err != nil || !found || string(loaded) != string(payload) {
		t.Fatalf("unexpected loaded bytes %v found=%v err=%v", loaded, found, err)
	}
}
