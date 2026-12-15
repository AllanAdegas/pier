// Command metricsagent is the Go reference for the optional Linux host collector.
package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

const (
	output       = "/run/pier-agent"
	snapshotName = "metrics-v1.json"
	tempName     = ".metrics-v1.tmp"
)

type section[T any] struct {
	Data  *T     `json:"data,omitempty"`
	Error string `json:"error,omitempty"`
}

func result[T any](data *T) section[T] {
	if data == nil {
		return section[T]{Error: "unavailable"}
	}
	return section[T]{Data: data}
}

type snapshot struct {
	Version      int       `json:"version"`
	BootID       string    `json:"boot_id"`
	Sequence     uint64    `json:"sequence"`
	CollectedAt  time.Time `json:"collected_at"`
	Interval     float64   `json:"interval_seconds"`
	Capabilities struct {
		Host section[host] `json:"host"`
		Disk section[disk] `json:"disk"`
	} `json:"capabilities"`
}

func publish(root *os.Root, data []byte) error {
	f, err := root.OpenFile(tempName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err == nil {
		err = f.Chmod(0640)
	}
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	return root.Rename(tempName, snapshotName)
}

func run() error {
	if os.Geteuid() == 0 {
		return os.ErrPermission
	}
	dir, set := os.LookupEnv("PIER_AGENT_DATA_DIR")
	if !set {
		dir = "/data/pier"
	}
	if !filepath.IsAbs(dir) || !utf8.ValidString(dir) {
		return os.ErrInvalid
	}
	interval := 5 * time.Second
	if raw, set := os.LookupEnv("PIER_AGENT_INTERVAL_MS"); set {
		ms, err := strconv.ParseUint(raw, 10, 32)
		if err != nil || ms < 250 || ms > 10000 {
			return os.ErrInvalid
		}
		interval = time.Duration(ms) * time.Millisecond
	}
	info, err := os.Lstat(output)
	if err != nil || !info.IsDir() {
		return os.ErrInvalid
	}
	root, err := os.OpenRoot(output)
	if err != nil {
		return err
	}
	defer root.Close()
	lock, err := root.Open(".")
	if err != nil {
		return err
	}
	defer lock.Close()
	var stat unix.Stat_t
	if err := unix.Fstat(int(lock.Fd()), &stat); err != nil || int(stat.Uid) != os.Geteuid() || stat.Mode&0027 != 0 {
		return os.ErrPermission
	}
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return err
	}
	// Only the lock holder may clean up a previous interrupted write.
	if err := root.Remove(tempName); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(dir)))
	var boot [16]byte
	rand.Read(boot[:])
	m := snapshot{Version: 1, BootID: hex.EncodeToString(boot[:])}
	previous := readCPU("/proc/stat")
	last := time.Now()
	for {
		time.Sleep(time.Until(last.Add(interval)))
		current := readCPU("/proc/stat")
		now := time.Now()
		elapsed := now.Sub(last)
		before := previous
		previous, last = current, now
		if elapsed <= 0 || elapsed > 15*time.Second {
			continue
		}
		m.Sequence++
		m.CollectedAt = now.UTC()
		m.Interval = elapsed.Seconds()
		m.Capabilities.Host = result(readHost("/proc", before, current))
		m.Capabilities.Disk = result(readDisk(dir, hash))
		data, err := json.Marshal(m)
		if err != nil {
			return err
		}
		if err := publish(root, data); err != nil {
			return err
		}
	}
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "pier-agent: collection stopped / coleta interrompida")
		os.Exit(1)
	}
}
