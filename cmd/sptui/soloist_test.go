//go:build unix

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fakeSoloist(t *testing.T, script string) string {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	path := filepath.Join(dir, "soloist")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nset -eu\n"+script), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSoloistSetupAndReuse(t *testing.T) {
	path := fakeSoloist(t, `
if [ "$1" = setup-api-key ]; then touch key; echo setup >> actions; exit 0; fi
case "$1 $2" in
  "ctl status") exit 2 ;;
  "ctl activate")
    [ -f running ] || exit 2
    if [ ! -f paired ]; then
      echo 'error: not logged in' >&2
      touch paired
      exit 3
    fi
    echo activated >> actions ;;
  "--device-name sptui Soloist")
    [ "$3 $4" = "--ws 127.0.0.1:0" ]
    if [ ! -f key ]; then
      echo 'Error: API key setup is incomplete. Run soloist setup-api-key' >&2
      exit 1
    fi
    trap 'rm running; exit 0' INT
    touch running
    while :; do sleep 0.05; done ;;
  *) exit 1 ;;
esac
`)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for i := range 2 {
		var out strings.Builder
		name, stop, err := startSoloist(ctx, path, "sptui Soloist", &out)
		if err != nil {
			t.Fatal(err)
		}
		stop()
		if name != "sptui Soloist" {
			t.Fatal(name)
		}
		if _, err := os.Stat("running"); !os.IsNotExist(err) {
			t.Fatal("daemon not stopped")
		}
		if strings.Contains(out.String(), "dashboard/soloist") != (i == 0) {
			t.Fatalf("run %d: %q", i, out.String())
		}
	}
	actions, err := os.ReadFile("actions")
	if err != nil || string(actions) != "setup\nactivated\nactivated\n" {
		t.Fatalf("actions %q, %v", actions, err)
	}
}

func TestSoloistRunning(t *testing.T) {
	path := fakeSoloist(t, `
case "$*" in
 "ctl status") echo 'soloist: running' ;;
 "ctl activate") touch activated ;;
 *) exit 1 ;;
esac
`)
	name, stop, err := startSoloist(t.Context(), path, "sptui Soloist", new(strings.Builder))
	if err != nil {
		t.Fatal(err)
	}
	stop()
	if name != "" {
		t.Fatal("assumed a name for an external device")
	}
	if _, err := os.Stat("activated"); err != nil {
		t.Fatal(err)
	}
}

func TestSoloistExpired(t *testing.T) {
	path := fakeSoloist(t, `
case "$1" in
 ctl) exit 2 ;;
 setup-api-key) touch setup ;;
 *) exit 10 ;;
esac
`)
	_, _, err := startSoloist(t.Context(), path, "sptui Soloist", new(strings.Builder))
	if err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatal(err)
	}
	if _, err := os.Stat("setup"); !os.IsNotExist(err) {
		t.Fatal("unexpected key prompt")
	}
}

func TestSoloistPairingCancelled(t *testing.T) {
	path := fakeSoloist(t, `
case "$*" in
 "ctl status") exit 2 ;;
 "ctl activate") echo 'error: not logged in' >&2; exit 3 ;;
 *) trap 'touch stopped; exit 0' INT
    while :; do sleep 0.05; done ;;
esac
`)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	var out strings.Builder
	_, _, err := startSoloist(ctx, path, "sptui Soloist", &out)
	if err == nil || !strings.Contains(out.String(), "select sptui Soloist") {
		t.Fatalf("prompt %q, err %v", out.String(), err)
	}
	if _, err := os.Stat("stopped"); err != nil {
		t.Fatal("daemon left running after cancellation", err)
	}
}
