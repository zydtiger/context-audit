package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/zydtiger/context-audit/internal/ctxaudit"
)

type multiString []string

func (m *multiString) String() string { return strings.Join(*m, ",") }
func (m *multiString) Set(v string) error {
	*m = append(*m, v)
	return nil
}

type boolFlag interface {
	IsBoolFlag() bool
}

var validHarnesses = map[string]bool{
	"":        true,
	"codex":   true,
	"claude":  true,
	"pi":      true,
	"agy":     true,
	"generic": true,
}

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "-h", "--help", "help":
		printUsage()
		os.Exit(0)
	case "startup":
		os.Exit(runScan("startup", os.Args[2:]))
	case "runtime":
		os.Exit(runScan("runtime", os.Args[2:]))
	case "compare":
		os.Exit(runCompare(os.Args[2:]))
	default:
		fmt.Fprintf(os.Stderr, "context-audit: unknown command %q\n", os.Args[1])
		printUsage()
		os.Exit(2)
	}
}

func printUsage() {
	fmt.Fprintf(os.Stderr, `Usage:
  context-audit startup [FILES...] [--harness codex|claude|pi|agy|generic] [--cwd DIR] [--exclude ID]... [--phase LABEL] [--global-file PATH]... [--project-file PATH]... [--catalog-file PATH]...
  context-audit runtime <FILES...> [--harness codex|claude|pi|agy|generic] [--cwd DIR] [--exclude ID]... [--phase LABEL] [--since ISO] [--until ISO]
  context-audit compare <BEFORE.json> <AFTER.json>
`)
}

func permuteFlags(fs *flag.FlagSet, args []string) []string {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if strings.HasPrefix(arg, "-") && arg != "-" {
			flags = append(flags, arg)
			trimmed := strings.TrimLeft(arg, "-")
			if strings.Contains(trimmed, "=") || trimmed == "h" || trimmed == "help" {
				continue
			}
			f := fs.Lookup(trimmed)
			if f == nil {
				continue
			}
			if bf, ok := f.Value.(boolFlag); ok && bf.IsBoolFlag() {
				continue
			}
			if i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
			continue
		}
		pos = append(pos, arg)
	}
	if len(pos) == 0 {
		return flags
	}
	return append(append(flags, "--"), pos...)
}

func parseFlags(fs *flag.FlagSet, args []string, usage string) (handled bool, code int) {
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "Usage: %s\n", usage)
		fs.PrintDefaults()
	}
	if err := fs.Parse(permuteFlags(fs, args)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return true, 0
		}
		return true, 2
	}
	return false, 0
}

func emitJSON(v any) int {
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		fmt.Fprintf(os.Stderr, "context-audit: encode json: %v\n", err)
		return 2
	}
	return 0
}

func runScan(mode string, args []string) int {
	fs := flag.NewFlagSet(mode, flag.ContinueOnError)
	harness := fs.String("harness", "", "force harness: codex, claude, pi, agy, or generic")
	cwd := fs.String("cwd", "", "require this recorded working directory")
	var exclude multiString
	fs.Var(&exclude, "exclude", "exclude session ID (repeatable)")
	phase := fs.String("phase", "", "non-sensitive task label for comparable samples")

	var (
		sinceStr, untilStr                  string
		globalFiles, projectFiles, catFiles multiString
	)
	if mode == "runtime" {
		fs.StringVar(&sinceStr, "since", "", "inclusive ISO timestamp with timezone")
		fs.StringVar(&untilStr, "until", "", "exclusive ISO timestamp with timezone")
	} else {
		fs.Var(&globalFiles, "global-file", "global instruction source file (repeatable)")
		fs.Var(&projectFiles, "project-file", "project instruction source file (repeatable)")
		fs.Var(&catFiles, "catalog-file", "skill catalog file (repeatable)")
	}

	if handled, code := parseFlags(fs, args, "context-audit "+mode+" [flags] [FILES...]"); handled {
		return code
	}
	if !validHarnesses[*harness] {
		fmt.Fprintf(os.Stderr, "context-audit %s: invalid --harness %q\n", mode, *harness)
		return 2
	}
	if mode == "runtime" && fs.NArg() == 0 {
		fmt.Fprintf(os.Stderr, "context-audit runtime: at least one transcript file is required\n")
		return 2
	}

	var sincePtr, untilPtr *time.Time
	if sinceStr != "" {
		t, err := ctxaudit.ParseISOInstant(sinceStr)
		if err != nil {
			fmt.Fprintf(os.Stderr, "context-audit runtime: invalid --since: %v\n", err)
			return 2
		}
		sincePtr = &t
	}
	if untilStr != "" {
		t, err := ctxaudit.ParseISOInstant(untilStr)
		if err != nil {
			fmt.Fprintf(os.Stderr, "context-audit runtime: invalid --until: %v\n", err)
			return 2
		}
		untilPtr = &t
	}

	report, err := ctxaudit.Scan(ctxaudit.ScanOptions{
		Mode:         mode,
		Files:        fs.Args(),
		Harness:      *harness,
		Cwd:          *cwd,
		Exclude:      exclude,
		Phase:        *phase,
		Since:        sincePtr,
		Until:        untilPtr,
		GlobalFiles:  globalFiles,
		ProjectFiles: projectFiles,
		CatalogFiles: catFiles,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "context-audit %s: %v\n", mode, err)
		return 2
	}
	return emitJSON(report)
}

func runCompare(args []string) int {
	fs := flag.NewFlagSet("compare", flag.ContinueOnError)
	if handled, code := parseFlags(fs, args, "context-audit compare <BEFORE.json> <AFTER.json>"); handled {
		return code
	}
	if fs.NArg() != 2 {
		fs.Usage()
		return 2
	}
	left, err := readJSONObject(fs.Arg(0))
	if err != nil {
		fmt.Fprintf(os.Stderr, "context-audit compare: cannot read input or invalid report structure\n")
		return 2
	}
	right, err := readJSONObject(fs.Arg(1))
	if err != nil {
		fmt.Fprintf(os.Stderr, "context-audit compare: cannot read input or invalid report structure\n")
		return 2
	}
	return emitJSON(ctxaudit.Compare(left, right))
}

func readJSONObject(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}
	if m == nil {
		return nil, fmt.Errorf("empty object")
	}
	return m, nil
}
