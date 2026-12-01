package main

import (
	"flag"
	"io"

	"github.com/efi0ng/agent-factory-tooling/internal/review/rate"
)

// rateCommand prints the records' counts per plan: findings by kind, confirmed code bugs, wrong tests and the rate.
func rateCommand(args []string, out, errs io.Writer) (int, error) {
	var records string
	if err := parse("rate", args, errs, func(f *flag.FlagSet) { f.StringVar(&records, "records", "", "a folder of <run>/result.json records") }, "records"); err != nil {
		return 0, err
	}
	plans, err := rate.Read(records)
	if err != nil {
		return 1, err
	}
	rate.Print(out, plans)
	return 0, nil
}
