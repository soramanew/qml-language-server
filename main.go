package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"time"

	"lexim/handler"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

const usage = `Usage: lexim [command]

Commands:
  (none)            Run the language server over stdio
  check [paths...]  Lint the QML files under paths (default: .). See lexim check --help
  version           Print the version
  help              Print this help
`

func main() {
	if len(os.Args) < 2 {
		serve()
		return
	}
	switch os.Args[1] {
	case "check":
		os.Exit(check(os.Args[2:]))
	case "version", "--version":
		printVersion()
	case "help", "--help", "-h":
		printUsage(os.Stdout)
	default:
		fmt.Fprintf(os.Stderr, "lexim: unknown command %q\n\n", os.Args[1])
		printUsage(os.Stderr)
		os.Exit(1)
	}
}

func printVersion() {
	fmt.Println("lexim", version)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	qmllint, err := handler.QmllintVersion(ctx)
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(qmllint)
}

func printUsage(w io.Writer) {
	_, _ = fmt.Fprint(w, usage)
}

func serve() {
	h := handler.New(nil)
	if err := h.Serve(context.Background()); err != nil {
		log.Fatalln(err)
	}
	os.Exit(0)
}

// check lints paths (the working directory by default) and returns the exit
// status: 0 clean, 1 findings, 2 the check itself failed.
func check(args []string) int {
	flags := flag.NewFlagSet("lexim check", flag.ContinueOnError)
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), "Usage: lexim check [options] [paths...]")
		flags.PrintDefaults()
	}
	ini := flags.String("qmlls-ini", "", "use this `file` instead of discovering .qmlls.ini per source")
	bare := flags.Bool("bare", false, "skip qmllint's default import directories")
	flags.BoolVar(bare, "b", false, "alias for --bare")
	if err := flags.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	paths := flags.Args()
	root, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "lexim:", err)
		return 2
	}
	if len(paths) == 0 {
		paths = []string{"."}
	}
	h := handler.New(nil)
	if err := h.ConfigureQmllint(*ini, *bare); err != nil {
		fmt.Fprintln(os.Stderr, "lexim:", err)
		return 2
	}
	findings, err := h.Check(context.Background(), root, paths, os.Stdout)
	if err != nil {
		fmt.Fprintln(os.Stderr, "lexim:", err)
		return 2
	}
	if findings > 0 {
		fmt.Fprintf(os.Stderr, "lexim: %d finding(s)\n", findings)
		return 1
	}
	return 0
}
