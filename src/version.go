package main

import (
	"strconv"
	"time"
)

// Build info; BuildDate is derived from BuildEpoch at process start.
var (
	Version      = "devel"
	CommitID     = "N/A"
	BuildDate    = "N/A"
	BuildEpoch   = "0"
	OfficialSite = ""
)

// buildEpoch parses the embedded Unix build timestamp.
func buildEpoch() int64 {
	epoch, err := strconv.ParseInt(BuildEpoch, 10, 64)
	if err != nil {
		return 0
	}
	return epoch
}

func buildDateFromEpoch(value string) string {
	epoch, err := strconv.ParseInt(value, 10, 64)
	if err != nil || epoch <= 0 {
		return "N/A"
	}
	return time.Unix(epoch, 0).UTC().Format(time.RFC3339)
}

// init derives BuildDate in RFC 3339 UTC from the embedded BuildEpoch.
func init() {
	BuildDate = buildDateFromEpoch(BuildEpoch)
}
