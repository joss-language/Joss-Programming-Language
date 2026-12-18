package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// A local binary carries only a format marker and an opaque project ID.
// The random key stays outside the project and survives repeated builds.
func localEnvironmentKey(dir string) ([]byte, []byte, error) {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return nil, nil, fmt.Errorf("local key unavailable, set JOSS_ENV_KEY")
	}
	project, err := filepath.Abs(dir)
	if err != nil {
		return nil, nil, err
	}
	project, err = filepath.EvalSymlinks(project)
	if err != nil {
		return nil, nil, err
	}
	id := sha256.Sum256([]byte(project))
	prefix := append([]byte("JOSSKEY1"), id[:]...)
	keys := filepath.Join(home, ".joss-env-keys")
	if err := os.Mkdir(keys, 0700); err != nil && !os.IsExist(err) {
		return nil, nil, err
	}
	info, err := os.Lstat(keys)
	if err != nil || !info.IsDir() || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
		return nil, nil, fmt.Errorf("unsafe local key directory, set JOSS_ENV_KEY")
	}
	path := filepath.Join(keys, hex.EncodeToString(id[:])+".key")
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		// Publish only a complete key. A concurrent compiler may win the link.
		f, err := os.CreateTemp(keys, ".new-")
		if err != nil {
			return nil, nil, err
		}
		defer os.Remove(f.Name())
		var secret [32]byte
		rand.Read(secret[:])
		_, err = f.WriteString(hex.EncodeToString(secret[:]))
		closeErr := f.Close()
		if err != nil {
			return nil, nil, err
		}
		if closeErr != nil {
			return nil, nil, closeErr
		}
		if err := os.Link(f.Name(), path); err != nil && !os.IsExist(err) {
			return nil, nil, err
		}
	}
	info, err = os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != 64 || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
		return nil, nil, fmt.Errorf("invalid local key file, set JOSS_ENV_KEY")
	}
	key, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	if _, err := hex.DecodeString(string(key)); err != nil {
		return nil, nil, fmt.Errorf("invalid local key, set JOSS_ENV_KEY")
	}
	return key, prefix, nil
}
