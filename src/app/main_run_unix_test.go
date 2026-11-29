//go:build !windows

package app

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/apimgr/airports/src/paths"
)

func TestRunStartsAndStopsWithInjectedListener(t *testing.T) {
	if os.Getenv("AIRPORTS_RUN_TEST_CHILD") == "1" {
		runInjectedListenerChild(t, os.Getenv("AIRPORTS_RUN_TEST_DIR"))
		return
	}

	workspace, err := paths.CreateTempDir()
	if err != nil {
		t.Fatalf("create project temp directory: %v", err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(workspace); err != nil {
			t.Errorf("remove project temp directory: %v", err)
		}
	})
	tempRoot := filepath.Join(workspace, "tmp")
	if err := os.Mkdir(tempRoot, 0o700); err != nil {
		t.Fatalf("create child temp root: %v", err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatalf("resolve test executable: %v", err)
	}
	childExecutable := filepath.Join(workspace, "app.test")
	if err := copyTestExecutable(executable, childExecutable); err != nil {
		t.Fatalf("copy test executable: %v", err)
	}
	args := []string{"-test.run=^TestRunStartsAndStopsWithInjectedListener$", "-test.timeout=90s"}
	child := exec.Command(childExecutable, args...)
	child.Env = childRunEnvironment(workspace, tempRoot)
	output, err := child.CombinedOutput()
	if err != nil {
		t.Fatalf("run server lifecycle in an isolated process: %v\n%s", err, output)
	}
}

func runInjectedListenerChild(t *testing.T, workspace string) {
	t.Helper()
	paths.SetStartedElevated(false)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen on an ephemeral loopback port: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan struct{})
	finished := make(chan error, 1)
	go func() {
		finished <- run(ctx, runConfig{
			Port: fmt.Sprint(port), Address: "127.0.0.1",
			ConfigDir: filepath.Join(workspace, "config"), DataDir: filepath.Join(workspace, "data"),
			CacheDir: filepath.Join(workspace, "cache"), LogDir: filepath.Join(workspace, "logs"),
			PIDFile: filepath.Join(workspace, "server.pid"), Color: "no", Listener: listener, Ready: ready,
			skipPrivilegeDropForTest: true,
		})
	}()
	select {
	case <-ready:
	case <-time.After(60 * time.Second):
		t.Fatal("server did not signal readiness")
	}
	client := &http.Client{Timeout: 5 * time.Second}
	response, err := client.Get("http://" + listener.Addr().String() + "/api/autodiscover")
	if err != nil {
		t.Fatalf("request ready server: %v", err)
	}
	if _, err := io.Copy(io.Discard, response.Body); err != nil {
		_ = response.Body.Close()
		t.Fatalf("read server response: %v", err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("autodiscover status = %d, want %d", response.StatusCode, http.StatusOK)
	}
	cancel()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatalf("server return after cancellation: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("server did not stop after cancellation")
	}
}

func copyTestExecutable(source, destination string) error {
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer func() { _ = input.Close() }()
	output, err := os.OpenFile(destination, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(output, input); err != nil {
		_ = output.Close()
		return err
	}
	return output.Close()
}

func childRunEnvironment(workspace, tempRoot string) []string {
	filtered := make([]string, 0, len(os.Environ())+4)
	for _, variable := range os.Environ() {
		key, _, _ := strings.Cut(variable, "=")
		switch key {
		case "AIRPORTS_RUN_TEST_CHILD", "AIRPORTS_RUN_TEST_DIR", "TMPDIR", "HOME", "CONFIG_DIR", "DATA_DIR", "CACHE_DIR", "LOG_DIR", "BACKUP_DIR", "PID_FILE", "DATABASE_URL", "DATABASE_DRIVER", "MODE", "DEBUG", "PORT", "LISTEN", "TZ":
			continue
		}
		filtered = append(filtered, variable)
	}
	return append(filtered,
		"AIRPORTS_RUN_TEST_CHILD=1",
		"AIRPORTS_RUN_TEST_DIR="+workspace,
		"TMPDIR="+tempRoot,
		"HOME="+workspace,
		"TZ=UTC",
		"NO_COLOR=1",
	)
}
