package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"
)

// Soloist owns both the key and the Connect session. Always use its default
// data directory so a previous pairing works here too.
func startSoloist(ctx context.Context, path, name string, out io.Writer) (string, func(), error) {
	status, err := soloistCtl(ctx, path, "status")
	if err == nil {
		if bytes.Contains(status, []byte("ws: not available")) {
			return "", nil, errors.New("restart the running Soloist with --ws 127.0.0.1:0")
		}
		// An independently started device can have any name. Activate it and
		// let the Web API target the active device, as in remote mode.
		err = activateSoloist(ctx, path, "", nil, out)
		return "", func() {}, err
	}
	if !exitCode(err, 2) {
		return "", nil, fmt.Errorf("checking daemon status: %w", err)
	}
	for attempt := 0; ; attempt++ {
		run, cancel := context.WithCancel(ctx)
		cmd := exec.CommandContext(run, path, "--device-name", name, "--ws", "127.0.0.1:0")
		cmd.Cancel = func() error {
			if err := cmd.Process.Signal(os.Interrupt); err != nil {
				return cmd.Process.Kill()
			}
			return nil
		}
		cmd.WaitDelay = 2 * time.Second
		var stderr startupOutput
		cmd.Stderr = &stderr
		if err := cmd.Start(); err != nil {
			cancel()
			return "", nil, err
		}
		done := make(chan struct{})
		var waitErr error
		go func() {
			waitErr = cmd.Wait()
			close(done)
		}()
		stop := func() {
			cancel()
			<-done
		}
		err := activateSoloist(ctx, path, name, done, out)
		if err == nil {
			return name, stop, nil
		}
		stop()
		if !errors.Is(err, errSoloistExited) {
			return "", nil, err
		}
		if exitCode(waitErr, 10) {
			return "", nil, errors.New("build expired, update Soloist")
		}
		if attempt != 0 || !bytes.Contains(stderr.buf.Bytes(), []byte("setup-api-key")) {
			return "", nil, fmt.Errorf("daemon stopped during startup (%v), check your Soloist installation and API key", waitErr)
		}
		fmt.Fprintln(out, "Spotify Soloist needs your personal Soloist API key from https://developer.spotify.com/dashboard/soloist")
		fmt.Fprintln(out, "Paste it below. Soloist will hide and save it.")
		setup := exec.CommandContext(ctx, path, "setup-api-key")
		setup.Stdin, setup.Stdout, setup.Stderr = os.Stdin, out, out
		if err := setup.Run(); err != nil {
			return "", nil, fmt.Errorf("setting up API key: %w", err)
		}
	}
}

// Keep only the initial diagnostic, even for a daemon running for days.
type startupOutput struct{ buf bytes.Buffer }

func (s *startupOutput) Write(p []byte) (int, error) {
	s.buf.Write(p[:min(len(p), 4096-s.buf.Len())])
	return len(p), nil
}

var errSoloistExited = errors.New("Soloist exited")

func activateSoloist(ctx context.Context, path, name string, done <-chan struct{}, out io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	start := time.Now()
	prompted := false
	for {
		msg, err := soloistCtl(ctx, path, "activate")
		if err == nil {
			return nil
		}
		switch {
		case exitCode(err, 2) && done != nil && time.Since(start) < 10*time.Second:
			// Waiting for Soloist to publish its local WebSocket address.
		case exitCode(err, 3) && bytes.Contains(msg, []byte("not logged in")):
			if !prompted && time.Since(start) >= 3*time.Second {
				if name == "" {
					name = "your running Soloist device"
				}
				fmt.Fprintf(out, "Open Spotify on your phone on the same Wi-Fi and select %s in Devices. Waiting for pairing…\n", name)
				prompted = true
			}
		default:
			return fmt.Errorf("could not activate the local device: %w", err)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for Soloist pairing: %w", ctx.Err())
		case <-done:
			return errSoloistExited
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func soloistCtl(ctx context.Context, path, command string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, path, "ctl", command).CombinedOutput()
}

func exitCode(err error, code int) bool {
	e, ok := errors.AsType[*exec.ExitError](err)
	return ok && e.ExitCode() == code
}
