// Package worker manages the pinned Pepper bot stream and worker lifecycle.
package worker

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
)

var (
	idPattern    = regexp.MustCompile("^[a-f0-9]{64}$")
	tokenPattern = regexp.MustCompile("^[A-Za-z0-9_-]+$")
)

type Config struct {
	Mode                      string
	node, bot, token, keyPath string
}

func FromEnv() (Config, error) {
	cfg := Config{
		node:    os.Getenv("PEPPER_NODE_ID"),
		bot:     os.Getenv("PEPPER_BOT_ID"),
		token:   os.Getenv("PEPPER_BOT_TOKEN"),
		Mode:    os.Getenv("PARCEL_MODE"),
		keyPath: os.Getenv("PARCEL_API_KEY_FILE"),
	}
	if !idPattern.MatchString(cfg.node) || !idPattern.MatchString(cfg.bot) ||
		cfg.node == cfg.bot || !tokenPattern.MatchString(cfg.token) {
		return Config{}, errors.New("check PEPPER_NODE_ID, PEPPER_BOT_ID and PEPPER_BOT_TOKEN")
	}
	if cfg.Mode == "" {
		cfg.Mode = "demo"
	}
	switch cfg.Mode {
	case "demo":
		if cfg.keyPath != "" {
			return Config{}, errors.New("remove PARCEL_API_KEY_FILE in demo mode")
		}
	case "test", "live":
		if cfg.keyPath == "" {
			return Config{}, errors.New("set PARCEL_API_KEY_FILE for provider tracking")
		}
	default:
		return Config{}, errors.New("PARCEL_MODE must be demo, test or live")
	}
	return cfg, validateRoute()
}

func private(f *os.File, dir bool) bool {
	info, err := f.Stat()
	if err != nil || info.Mode().Perm()&0077 != 0 {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Geteuid()) && ((dir && info.IsDir()) || (!dir && info.Mode().IsRegular()))
}

func (cfg Config) APIKey() (string, error) {
	if cfg.Mode == "demo" {
		return "", nil
	}
	f, err := os.OpenFile(cfg.keyPath, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", errors.New("cannot open provider key file")
	}
	defer f.Close()
	if !private(f, false) {
		return "", errors.New("provider key requires an owner-only regular file (0600)")
	}
	data, err := io.ReadAll(io.LimitReader(f, 1025))
	key := strings.TrimSpace(string(data))
	if err != nil || len(data) > 1024 || key == "" || strings.ContainsAny(key, " \n\r\t") {
		return "", errors.New("provide one key in the provider key file")
	}
	return key, nil
}

// Lock the directory itself, so one owner cannot accidentally open two
// journals against the same files. A crashed process releases the lock.
func (cfg Config) Lock(dir string) (*os.File, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, errors.New("cannot create worker state directory")
	}
	f, err := os.OpenFile(filepath.Clean(dir), os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, errors.New("cannot open worker state directory")
	}
	if !private(f, true) {
		f.Close()
		return nil, errors.New("worker state requires an owner-only directory (0700)")
	}
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		f.Close()
		return nil, errors.New("cannot lock state directory, is Parcel already running?")
	}
	if err := cfg.pin(dir); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// The service additionally binds individual account journals to the bot.
func (cfg Config) pin(dir string) error {
	path := filepath.Join(dir, ".parcel-node")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err == nil {
		_, err = f.WriteString(cfg.node)
		if err == nil {
			err = f.Sync()
		}
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err == nil {
			return nil
		}
		return errors.New("cannot persist Pepper node binding")
	}
	f, err = os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return errors.New("cannot open Pepper node binding")
	}
	defer f.Close()
	if !private(f, false) {
		return errors.New("node binding must be a private file")
	}
	raw, err := io.ReadAll(io.LimitReader(f, 65))
	if err != nil || string(raw) != cfg.node {
		return errors.New("state directory does not match Pepper node")
	}
	return nil
}
