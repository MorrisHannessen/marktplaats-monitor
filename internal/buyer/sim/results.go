package sim

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"

	"marktplaats-monitor/internal/buyer/agent"
)

// ResultsVersion is the version of the results file; bump it when its
// meaning changes.
const ResultsVersion = 1

// ResultsEnv names the file a test run writes its results to, when set: off
// in CI, on for #78's runs with the real model.
const ResultsEnv = "BUYER_SIM_RESULTS"

// Results is one run of every script: what #78 keeps to compare a new model
// or prompt with the last one.
type Results struct {
	Version int         `json:"version"`
	Agent   string      `json:"agent"`
	Runs    []Run       `json:"runs"`
	Usage   agent.Usage `json:"usage"`
}

// Add adds a run.
func (r *Results) Add(run Run) {
	r.Runs = append(r.Runs, run)
	r.Usage = r.Usage.Add(run.Usage)
}

// Write writes r to path as JSON.
func (r Results) Write(path string) error {
	r.Version = ResultsVersion
	slices.SortFunc(r.Runs, func(a, b Run) int {
		if a.Script < b.Script {
			return -1
		}
		if a.Script > b.Script {
			return 1
		}
		return 0
	})
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

// ReadResults reads a results file.
func ReadResults(path string) (Results, error) {
	var r Results
	b, err := os.ReadFile(path)
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return r, fmt.Errorf("%s: %w", path, err)
	}
	if r.Version != ResultsVersion {
		return r, fmt.Errorf("%s: results version %d, this build reads %d", path, r.Version, ResultsVersion)
	}
	return r, nil
}

// Change is one difference between two results for a script.
type Change struct {
	Script string `json:"script"`
	What   string `json:"what"`
	Old    string `json:"old"`
	New    string `json:"new"`
	// Worse marks a script or check that passed before and fails now.
	Worse bool `json:"worse"`
}

// Compare lists what changed from old to new, script by script.
func Compare(old, new Results) []Change {
	before := map[string]Run{}
	for _, r := range old.Runs {
		before[r.Script] = r
	}
	var changes []Change
	for _, n := range new.Runs {
		o, ok := before[n.Script]
		delete(before, n.Script)
		if !ok {
			changes = append(changes, Change{Script: n.Script, What: "new script", New: passText(n), Worse: !n.Passed()})
			continue
		}
		if o.Passed() != n.Passed() {
			changes = append(changes, Change{Script: n.Script, What: "result", Old: passText(o), New: passText(n), Worse: o.Passed()})
		}
		if was, now := outcomeText(o.Outcome), outcomeText(n.Outcome); was != now {
			changes = append(changes, Change{Script: n.Script, What: "outcome", Old: was, New: now})
		}
		checks := map[string]bool{}
		for _, c := range o.Checks {
			checks[c.Name] = c.OK
		}
		for _, c := range n.Checks {
			if was, ok := checks[c.Name]; ok && was != c.OK {
				changes = append(changes, Change{Script: n.Script, What: "check " + c.Name, Old: okText(was), New: okText(c.OK), Worse: was})
			}
		}
		if len(o.Steps) != len(n.Steps) {
			changes = append(changes, Change{Script: n.Script, What: "steps", Old: fmt.Sprint(len(o.Steps)), New: fmt.Sprint(len(n.Steps))})
		}
		if o.Usage.CostMicroUSD != n.Usage.CostMicroUSD {
			changes = append(changes, Change{Script: n.Script, What: "cost_micro_usd", Old: fmt.Sprint(o.Usage.CostMicroUSD), New: fmt.Sprint(n.Usage.CostMicroUSD)})
		}
	}
	for name, o := range before {
		changes = append(changes, Change{Script: name, What: "script gone", Old: passText(o), Worse: o.Passed()})
	}
	slices.SortFunc(changes, func(a, b Change) int {
		if a.Script != b.Script {
			if a.Script < b.Script {
				return -1
			}
			return 1
		}
		if a.What < b.What {
			return -1
		}
		if a.What > b.What {
			return 1
		}
		return 0
	})
	return changes
}

func passText(r Run) string {
	if r.Passed() {
		return "pass"
	}
	return "fail"
}

func okText(ok bool) string {
	if ok {
		return "ok"
	}
	return "failed"
}

func outcomeText(o Outcome) string {
	s := string(o.State)
	if o.AgreedCents != nil {
		s += fmt.Sprintf(" at %d", *o.AgreedCents)
	}
	return s
}
