package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/countingticks/openvatra/core/internal/host"
)

// dropFlags removes the named bool flags and the named flags that take a value, order kept.
func dropFlags(args []string, bools, valued []string) []string {
	out := []string{}
	for i := 0; i < len(args); i++ {
		name, hasValue, ok := flagName(args[i])
		switch {
		case ok && slices.Contains(bools, name):
		case ok && slices.Contains(valued, name):
			if !hasValue {
				i++ // the value is the next argument
			}
		default:
			out = append(out, args[i])
		}
	}
	return out
}

// flagName splits "-name", "--name" or either with "=value" into the name and whether the value is attached.
func flagName(arg string) (name string, hasValue, ok bool) {
	if !strings.HasPrefix(arg, "-") || arg == "-" || arg == "--" {
		return "", false, false
	}
	name = strings.TrimPrefix(strings.TrimPrefix(arg, "-"), "-")
	name, _, hasValue = strings.Cut(name, "=")
	return name, hasValue, true
}

// hostArgs is the fingerprint part of our arguments: everything but the flags that only say how this run started.
func hostArgs(args []string) []string {
	return dropFlags(args, []string{"detach"}, []string{"port", "parent-pid"})
}

// exePath is this executable's real path, symlinks resolved, so two starts of the same build compare equal.
func exePath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(exe)
}

// writeReady prints the one JSON line main waits for.
func writeReady(w io.Writer, port, pid int) error {
	return json.NewEncoder(w).Encode(map[string]any{
		"event":   "ready",
		"port":    port,
		"pid":     pid,
		"version": version,
	})
}

// detachTimeout is how long the launcher waits for the core it started to write core.json.
const detachTimeout = 15 * time.Second

// detachCore starts this exe with args as a core that outlives us and prints its ready line. The core is the same
// build, so the ready line's version is ours.
func detachCore(args []string, dataDir string, stdout, stderr io.Writer) error {
	exe, err := exePath()
	if err != nil {
		return err
	}
	r, err := host.Detach(exe, args, dataDir, detachTimeout)
	if errors.Is(err, host.ErrRunning) {
		if _, err := fmt.Fprintln(stdout, `{"event":"running"}`); err != nil {
			return err
		}
		return host.ErrRunning
	}
	if err != nil {
		return err
	}
	if !r.Breakaway {
		fmt.Fprintln(stderr, "core: started without breakaway from the job; it may stop with its starter")
	}
	return writeReady(stdout, r.Port, r.PID)
}

// Vars so tests can shorten them.
var (
	stopRequestTimeout = 3 * time.Second // a core that does not answer /shutdown by then counts as hung
	stopWait           = 8 * time.Second // how long a stopping core gets to exit
)

// stopCore asks the core named by dataDir's core.json to shut down and waits for it to exit. No core, or a stale file
// whose core does not answer as ours, is not an error: there is nothing to stop. It never kills and never deletes
// core.json, and the token never reaches stderr.
func stopCore(dataDir string, stderr io.Writer) error {
	d, err := host.ReadDiscovery(dataDir)
	if errors.Is(err, host.ErrNoDiscovery) {
		fmt.Fprintln(stderr, "core: no core is running")
		return nil
	}
	if err != nil {
		fmt.Fprintln(stderr, "core: core.json is unreadable:", err)
		return nil
	}

	req, err := http.NewRequest(http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/shutdown", d.Port), nil)
	if err != nil {
		fmt.Fprintf(stderr, "core: no core from core.json is running (%v)\n", err)
		return nil
	}
	req.Header.Set("Authorization", "Bearer "+d.Token)
	resp, err := (&http.Client{Timeout: stopRequestTimeout}).Do(req)
	var netErr net.Error
	switch {
	case err == nil:
		resp.Body.Close()
		if resp.StatusCode != http.StatusAccepted {
			fmt.Fprintf(stderr, "core: no core from core.json is running (status %d)\n", resp.StatusCode)
			return nil
		}
	case errors.As(err, &netErr) && netErr.Timeout():
		// Connected but no answer: a hung core, so wait on its pid as after a 202.
	default:
		// A refused connection: the file is stale and its pid may already belong to another process.
		fmt.Fprintf(stderr, "core: no core from core.json is running (%v)\n", err)
		return nil
	}

	exited, err := host.WaitExit(d.PID, stopWait)
	if err != nil {
		return err
	}
	if !exited {
		return fmt.Errorf("core (pid %d) is still running", d.PID)
	}
	return nil
}
