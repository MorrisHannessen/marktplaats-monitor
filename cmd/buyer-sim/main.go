// Command buyer-sim compares two results files of the fake-seller runs
// (internal/buyer/sim, #84): what changed per script, and exit code 1 when
// something that passed fails now. #78 uses it to compare a new model or
// prompt with the last run.
//
//	go run ./cmd/buyer-sim compare old.json new.json
package main

import (
	"fmt"
	"io"
	"os"

	"marktplaats-monitor/internal/buyer/sim"
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, out, errs io.Writer) int {
	if len(args) != 3 || args[0] != "compare" {
		fmt.Fprintln(errs, "usage: buyer-sim compare old.json new.json")
		return 2
	}
	old, err := sim.ReadResults(args[1])
	if err != nil {
		fmt.Fprintln(errs, err)
		return 2
	}
	now, err := sim.ReadResults(args[2])
	if err != nil {
		fmt.Fprintln(errs, err)
		return 2
	}
	changes := sim.Compare(old, now)
	worse := false
	for _, c := range changes {
		mark := " "
		if c.Worse {
			mark, worse = "!", true
		}
		fmt.Fprintf(out, "%s %s: %s %s -> %s\n", mark, c.Script, c.What, c.Old, c.New)
	}
	fmt.Fprintf(out, "%d changes; cost %d -> %d micro-USD\n", len(changes), old.Usage.CostMicroUSD, now.Usage.CostMicroUSD)
	if worse {
		return 1
	}
	return 0
}
