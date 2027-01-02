// Command header trains and evaluates the model that sq uses to detect a header
// row. It uses internal/headerdetect of this checkout, so its rules and features
// are the ones that sq runs. See ../README.md.
package main

import (
	"flag"
	"io"
	"os"
	"runtime/debug"

	"github.com/neilotoole/sq/libsq/core/errz"
)

const usage = `usage: go run ./header COMMAND [flags] [args]

  data                         download the training and test data, and check it
  words SAMPLES OUT            write the words of each sample, for the list of names
  features SAMPLES OUT         write the features of each copy, for training
  scores -model M SAMPLES OUT  write the model's score of each copy, to check training
  eval -model NAME=PATH ...    count the errors of one or more models

Run "go run ./header COMMAND -h" for the flags of a command.`

func main() {
	// The tables are small and many, so by default the garbage collector runs all the time, and the CPUs wait
	// for each other. This takes about a fifth less time, and uses up to 1 GB more memory.
	if os.Getenv("GOGC") == "" {
		debug.SetGCPercent(400)
	}
	if err := run(os.Args[1:], os.Stdout); err != nil {
		logError(os.Stderr, err.Error())
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	if len(args) == 0 {
		return errz.Errorf("no command\n%s", usage)
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	switch args[0] {
	case "data":
		return dataCmd(fs, args[1:], out)
	case "words":
		return wordsCmd(fs, args[1:])
	case "features":
		return featuresCmd(fs, args[1:])
	case "scores":
		return scoresCmd(fs, args[1:])
	case "eval":
		return evalCmd(fs, args[1:], out)
	default:
		return errz.Errorf("no command %q\n%s", args[0], usage)
	}
}
