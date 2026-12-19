package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/apimgr/airports/src/app"
	"github.com/apimgr/airports/src/config"
	"github.com/apimgr/airports/src/ssl"
)

func main() {
	if ssl.DNSProviderWorkerRequested() {
		if err := ssl.RunDNSProviderWorker(os.Stdin, os.Stdout); err != nil {
			os.Exit(1)
		}
		return
	}
	cfg, err := config.Load(os.Args[1:])
	if err != nil {
		binaryName := filepath.Base(os.Args[0])
		fmt.Fprintf(os.Stderr, "%s: %v\n", binaryName, err)
		var usageError config.UsageError
		if errors.As(err, &usageError) {
			fmt.Fprintf(os.Stderr, "Run %s --help for usage.\n", binaryName)
			os.Exit(2)
		}
		os.Exit(78)
	}
	cfg.Version = Version
	cfg.CommitID = CommitID
	cfg.BuildEpoch = BuildEpoch
	cfg.OfficialSite = OfficialSite
	cfg.Launch.BinaryName = filepath.Base(os.Args[0])
	if err := app.Run(context.Background(), *cfg); err != nil {
		os.Exit(runErrorExitCode(os.Stderr, cfg.Launch.BinaryName, err))
	}
}

func runErrorExitCode(stderr io.Writer, binaryName string, err error) int {
	var exitError app.ExitError
	if errors.As(err, &exitError) {
		return exitError.Code
	}
	if _, writeErr := fmt.Fprintf(stderr, "%s: %v\n", binaryName, err); writeErr != nil {
		return 1
	}
	var usageError config.UsageError
	if errors.As(err, &usageError) {
		if _, writeErr := fmt.Fprintf(stderr, "Run %s --help for usage.\n", binaryName); writeErr != nil {
			return 1
		}
		return 2
	}
	return 1
}
