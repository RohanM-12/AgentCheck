// Package cache stores provider responses on disk keyed by request hash.
package cache

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Cache is a directory of response files named after their request hash.
type Cache struct {
	dir string
}

// Open prepares the cache directory, creating it when missing.
func Open(dir string) (*Cache, error) {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return nil, errors.New("cache: directory is required")
	}
	if err := os.MkdirAll(trimmed, 0o755); err != nil {
		return nil, fmt.Errorf("cache: create directory: %w", err)
	}
	return &Cache{dir: trimmed}, nil
}

// Key hashes the given parts into a stable filename-safe key.
func Key(parts ...string) string {
	digest := sha256.New()
	var length [8]byte
	for _, part := range parts {
		binary.BigEndian.PutUint64(length[:], uint64(len(part)))
		digest.Write(length[:])
		digest.Write([]byte(part))
	}
	return hex.EncodeToString(digest.Sum(nil))
}

// Get returns the cached value for key, reporting whether it exists.
func (c *Cache) Get(key string) ([]byte, bool, error) {
	if err := validateKey(key); err != nil {
		return nil, false, err
	}
	data, err := os.ReadFile(c.path(key))
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("cache: read %s: %w", key, err)
	}
	return data, true, nil
}

// Put writes value under key atomically so readers never see partial files.
func (c *Cache) Put(key string, value []byte) error {
	if err := validateKey(key); err != nil {
		return err
	}
	if err := os.MkdirAll(c.dir, 0o755); err != nil {
		return fmt.Errorf("cache: create directory: %w", err)
	}
	temporary, err := os.CreateTemp(c.dir, key+".tmp-*")
	if err != nil {
		return fmt.Errorf("cache: create temp file: %w", err)
	}
	temporaryName := temporary.Name()
	cleanup := func() {
		_ = temporary.Close()
		_ = os.Remove(temporaryName)
	}
	if _, err := temporary.Write(value); err != nil {
		cleanup()
		return fmt.Errorf("cache: write %s: %w", key, err)
	}
	if err := temporary.Close(); err != nil {
		_ = os.Remove(temporaryName)
		return fmt.Errorf("cache: close %s: %w", key, err)
	}
	if err := os.Rename(temporaryName, c.path(key)); err != nil {
		_ = os.Remove(temporaryName)
		return fmt.Errorf("cache: store %s: %w", key, err)
	}
	return nil
}

// Dir returns the directory backing the cache.
func (c *Cache) Dir() string {
	return c.dir
}

func (c *Cache) path(key string) string {
	return filepath.Join(c.dir, key+".json")
}

func validateKey(key string) error {
	if len(key) != 64 {
		return fmt.Errorf("cache: invalid key length %d", len(key))
	}
	if _, err := hex.DecodeString(key); err != nil {
		return errors.New("cache: key must be hex encoded")
	}
	return nil
}
