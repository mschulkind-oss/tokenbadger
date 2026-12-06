package backtest

import (
	"context"
	"flag"
	"fmt"
	"io"
	"path/filepath"
)

func basename(s string) string { return filepath.Base(s) }

const help = "Private offline billing-backtest v1\nexport --input-root ROOT --database FILE --scope FILE --ack-closed --out-dir DIR --out FILE\ncompare --input-root ROOT --estimate FILE --scope FILE [--delivery FILE [--prior FILE]] --out-dir DIR --out FILE\nNo AWS access. Closed owned copy only. Usage-line USD subtotal, never a session invoice.\n"

// Operator contract: docs/reference/offline-billing-backtest.md.
// Run emits only fixed safe messages. Detailed evidence is written to private files.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprint(stdout, help)
		return 0
	}
	command := args[0]
	if command != "export" && command != "compare" {
		fmt.Fprintln(stderr, "invalid-flags")
		return 2
	}
	fs := flag.NewFlagSet("billing-backtest", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	root := fs.String("input-root", "", "")
	scopeName := fs.String("scope", "", "")
	outDir := fs.String("out-dir", "", "")
	out := fs.String("out", "", "")
	var db, estimateName, deliveryName, priorName string
	var ack bool
	if command == "export" {
		fs.StringVar(&db, "database", "", "")
		fs.BoolVar(&ack, "ack-closed", false, "")
	} else {
		fs.StringVar(&estimateName, "estimate", "", "")
		fs.StringVar(&deliveryName, "delivery", "", "")
		fs.StringVar(&priorName, "prior", "", "")
	}
	if err := fs.Parse(args[1:]); err == flag.ErrHelp {
		fmt.Fprint(stdout, help)
		return 0
	} else if err != nil || fs.NArg() != 0 || *root == "" || *scopeName == "" || *outDir == "" || *out == "" || command == "export" && (db == "" || !ack) || command == "compare" && (estimateName == "" || priorName != "" && deliveryName == "") {
		fmt.Fprintln(stderr, "invalid-flags")
		return 2
	}
	err := func() error {
		r, e := openInputs(ctx, *root)
		if e != nil {
			return e
		}
		defer r.root.Close()
		s, sh, e := loadScope(r, *scopeName)
		if e != nil {
			return e
		}
		var value any
		if command == "export" {
			value, e = export(r, db, s, sh)
		} else {
			var est estimate
			var eh string
			eh, e = r.json(estimateName, maxBytes, &est)
			if e == nil {
				e = estimateValid(est, s, sh)
				if e == nil {
					e = projectEstimate(&est)
				}
			}
			if e == nil {
				value, e = compare(r, s, sh, est, eh, deliveryName, priorName)
			}
		}
		if e != nil {
			return e
		}
		if e = r.verify(); e != nil {
			return e
		}
		return publish(ctx, *outDir, *out, value)
	}()
	if err != nil {
		code := "operation-failed"
		if e, ok := err.(safeError); ok {
			code = string(e)
		}
		fmt.Fprintln(stderr, code)
		if code == "invalid-schema" || code == "invalid-flags" {
			return 2
		}
		return 1
	}
	fmt.Fprintln(stdout, "completed receipts=1")
	return 0
}
