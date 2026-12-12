package main

import (
	"context"
	"fmt"
	"log"
	"os"

	"lexim/handler"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "check" {
		os.Exit(check(os.Args[2:]))
	}
	h := handler.New(nil)
	if err := h.Serve(context.Background()); err != nil {
		log.Fatalln(err)
	}
	os.Exit(0)
}

// check lints paths (the working directory by default) and returns the exit
// status: 0 clean, 1 findings, 2 the check itself failed.
func check(paths []string) int {
	root, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "lexim:", err)
		return 2
	}
	if len(paths) == 0 {
		paths = []string{"."}
	}
	findings, err := handler.New(nil).Check(context.Background(), root, paths, os.Stdout)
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
