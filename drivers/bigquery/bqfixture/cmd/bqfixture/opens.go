package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"regexp"
	"slices"
	"time"

	"github.com/neilotoole/sq/drivers/bigquery/internal/opentrace"
	"github.com/neilotoole/sq/libsq/core/errz"
)

// slowOpen is how long an open can take before writeOpens lists it. The limit
// of an open is ten seconds, unless option conn.open-timeout is set.
const slowOpen = 3 * time.Second

// pkgRe matches a package path. Other text isn't printed as one.
var pkgRe = regexp.MustCompile(`^[\w./-]+$`)

// writeOpens prints the opens of BigQuery sources that the log lines in file,
// which is "go test -json" output, describe. The rest of a log line is never
// printed, because it can have secrets.
func writeOpens(stdout io.Writer, file string) error {
	f, err := os.Open(file) //nolint:gosec // The path is the user's own argument.
	if err != nil {
		return errz.Err(err)
	}
	defer f.Close()

	var opens, listed int
	stepTimes := map[string][]time.Duration{}
	br := bufio.NewReader(f)
	for eof := false; !eof; {
		var line []byte
		line, err = br.ReadBytes('\n')
		if eof = errors.Is(err, io.EOF); err != nil && !eof {
			return errz.Wrap(err, "read test output")
		}
		var ev struct {
			Time    time.Time
			Action  string
			Package string
			Output  string
		}
		if json.Unmarshal(line, &ev) != nil || ev.Action != "output" {
			continue
		}
		sum, ok := opentrace.Parse(ev.Output)
		if !ok {
			continue
		}

		opens++
		if sum.Result == opentrace.ResultOK {
			// The steps of other opens may be unfinished.
			stepTimes["total"] = append(stepTimes["total"], sum.Total)
			for _, st := range sum.Steps {
				stepTimes[st.Name] = append(stepTimes[st.Name], st.Time)
			}
			if sum.Total < slowOpen {
				continue
			}
		}
		if !pkgRe.MatchString(ev.Package) {
			ev.Package = "?"
		}
		listed++
		// The event's time is when the open ended.
		if _, err = fmt.Fprintf(stdout, "OPEN %s %s %s\n",
			ev.Time.UTC().Format("15:04:05.000"), ev.Package, sum); err != nil {
			return errz.Err(err)
		}
	}

	if _, err = fmt.Fprintf(stdout, "%d opens, of which %d failed or took over %s\n",
		opens, listed, slowOpen); err != nil {
		return errz.Err(err)
	}
	for _, name := range slices.Sorted(maps.Keys(stepTimes)) {
		times := stepTimes[name]
		slices.Sort(times)
		n := len(times)
		if _, err = fmt.Fprintf(stdout, "  %-16s n=%d median=%dms p99=%dms max=%dms\n", name, n,
			times[n/2].Milliseconds(), times[n*99/100].Milliseconds(), times[n-1].Milliseconds()); err != nil {
			return errz.Err(err)
		}
	}
	return nil
}
