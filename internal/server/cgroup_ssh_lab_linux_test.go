//go:build cgrouplab

package server

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"pier/internal/platform/executor"
)

// TestCgroupSSHLab collects container usage the way a remote server is read:
// Pier's SSH executor against an SSH server on this host, which runs each
// command with sh. A docker shim lists LAB_LISTING as running containers and
// logs any `docker stats` call (the fallback). tools/cgrouplab.sh pauses,
// stops and restarts containers from outside while the rounds run.
func TestCgroupSSHLab(t *testing.T) {
	rounds, err := strconv.Atoi(os.Getenv("ROUNDS"))
	if err != nil || rounds < 1 || os.Geteuid() == 0 {
		t.Fatal("invalid lab setup")
	}
	bin := t.TempDir()
	statsLog := filepath.Join(bin, "stats.log")
	writeDockerShim(t, bin, statsLog)
	target, sessions := labSSHServer(t, bin)
	ex := executor.NewSSH(target)
	defer ex.Close()

	var latencies []time.Duration
	outcomes := map[string]int{}
	for round := range rounds {
		before := sessions.Load()
		started := time.Now()
		usage, err := readContainerUsage(t.Context(), ex)
		elapsed := time.Since(started)
		outcome := "cgroup"
		if _, statErr := os.Stat(statsLog); statErr == nil {
			outcome = "docker-stats"
			_ = os.Remove(statsLog)
		}
		if err != nil {
			outcome += "-error"
			t.Logf("round=%d error=%v", round, err)
		}
		outcomes[outcome]++
		if outcome == "cgroup" {
			latencies = append(latencies, elapsed)
			for _, u := range usage {
				cpu, ok := parsePercentText(u.CPUPercent)
				if !ok || cpu > 60 {
					t.Errorf("round %d: implausible cpu %q for %s", round, u.CPUPercent, u.Name)
				}
			}
		}
		t.Logf("round=%d outcome=%s sessions=%d elapsed_ms=%d", round, outcome, sessions.Load()-before, elapsed.Milliseconds())
		time.Sleep(250 * time.Millisecond)
	}
	slices.Sort(latencies)
	if n := len(latencies); n > 0 {
		t.Logf("summary outcomes=%v cgroup_p50_ms=%d cgroup_p95_ms=%d", outcomes,
			latencies[n/2].Milliseconds(), latencies[(95*n-1)/100].Milliseconds())
	}
}

func parsePercentText(text string) (float64, bool) {
	value, err := strconv.ParseFloat(strings.TrimSuffix(text, "%"), 64)
	return value, err == nil && value >= 0
}

func writeDockerShim(t *testing.T, bin, statsLog string) {
	t.Helper()
	shim := `#!/bin/sh
case "$*" in
  "ps -a "*) printf '%s\n' "$LAB_LISTING" ;;
  "ps -q "*) ;;
  stats*) echo "$*" >> ` + statsLog + `; exit 1 ;;
  *) exit 2 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(shim), 0o755); err != nil {
		t.Fatal(err)
	}
}

// labSSHServer is a minimal sshd: one exec per session, run with sh -c.
func labSSHServer(t *testing.T, bin string) (executor.SSHTarget, *atomic.Int64) {
	t.Helper()
	_, hostKey, _ := ed25519.GenerateKey(rand.Reader)
	_, clientKey, _ := ed25519.GenerateKey(rand.Reader)
	hostSigner, _ := ssh.NewSignerFromKey(hostKey)
	clientSigner, _ := ssh.NewSignerFromKey(clientKey)
	config := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		if string(key.Marshal()) != string(clientSigner.PublicKey().Marshal()) {
			return nil, errors.New("unknown key")
		}
		return nil, nil
	}}
	config.AddHostKey(hostSigner)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	var sessions atomic.Int64
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go serveLabConn(conn, config, bin, &sessions)
		}
	}()
	encoded, _ := ssh.MarshalPrivateKey(clientKey, "lab")
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	portNumber, _ := strconv.Atoi(port)
	return executor.SSHTarget{Host: "127.0.0.1", Port: portNumber, User: "lab",
		PrivateKey:   string(pem.EncodeToMemory(encoded)),
		KnownHostKey: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(hostSigner.PublicKey())))}, &sessions
}

func serveLabConn(conn net.Conn, config *ssh.ServerConfig, bin string, sessions *atomic.Int64) {
	peer, channels, requests, err := ssh.NewServerConn(conn, config)
	if err != nil {
		conn.Close()
		return
	}
	defer peer.Close()
	go ssh.DiscardRequests(requests)
	for incoming := range channels {
		channel, channelRequests, err := incoming.Accept()
		if err != nil {
			continue
		}
		go func() {
			defer channel.Close()
			for req := range channelRequests {
				if req.Type != "exec" {
					_ = req.Reply(false, nil)
					continue
				}
				_ = req.Reply(true, nil)
				sessions.Add(1)
				var request struct{ Command string }
				_ = ssh.Unmarshal(req.Payload, &request)
				cmd := exec.Command("sh", "-c", request.Command)
				cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
				cmd.Stdout, cmd.Stderr = channel, channel.Stderr()
				status := uint32(0)
				if err := cmd.Run(); err != nil {
					status = 1
					if exit, ok := err.(*exec.ExitError); ok {
						status = uint32(exit.ExitCode())
					}
				}
				_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
				return
			}
		}()
	}
}
