// Command wardbell-dataset writes a deterministic synthetic dataset of labeled
// verifier examples, split by scenario family. Every record is marked
// synthetic. The labels are constructed from the scenario, not measured, so the
// output cannot support a claim about real detection accuracy. It never calls a
// model and never changes the scorer.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"openward/src/wardbell/dataset"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "wardbell dataset:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout io.Writer) error {
	defaults := dataset.DefaultSplit()
	flags := flag.NewFlagSet("wardbell-dataset", flag.ContinueOnError)
	seed := flags.Int64("seed", 1, "random seed; the same seed and options write identical files")
	perFamily := flags.Int("per-family", 200, "examples generated for each scenario family (at least 2)")
	out := flags.String("out", "", "output directory (required; must not already contain train.jsonl)")
	train := flags.String("train", strings.Join(defaults.Train, ","), "comma-separated families in the train split")
	val := flags.String("val", strings.Join(defaults.Val, ","), "comma-separated families in the val split")
	test := flags.String("test", strings.Join(defaults.Test, ","), "comma-separated families in the test split")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	if *out == "" {
		return fmt.Errorf("--out is required")
	}

	var split dataset.Split
	var err error
	if split.Train, err = dataset.ParseFamilyList(*train); err != nil {
		return fmt.Errorf("--train: %w", err)
	}
	if split.Val, err = dataset.ParseFamilyList(*val); err != nil {
		return fmt.Errorf("--val: %w", err)
	}
	if split.Test, err = dataset.ParseFamilyList(*test); err != nil {
		return fmt.Errorf("--test: %w", err)
	}

	result, err := dataset.GenerateWithSplit(*seed, *perFamily, split)
	if err != nil {
		return err
	}
	if err := dataset.Write(*out, result); err != nil {
		return err
	}
	if _, err := fmt.Fprint(stdout, dataset.FormatBandTable(result)); err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "wrote %s, %s, %s and %s to %s\n", dataset.TrainFile, dataset.ValFile, dataset.TestFile, dataset.ManifestFile, *out)
	return err
}
