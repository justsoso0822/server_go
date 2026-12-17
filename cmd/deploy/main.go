package main

import (
	"context"
	"errors"
	"fmt"
	"os"
)

func main() {
	if err := runCLI(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		var usage *usageError
		if errors.As(err, &usage) {
			printUsage()
		}
		os.Exit(1)
	}
}

func runCLI(args []string) error {
	root, err := projectRoot()
	if err != nil {
		return err
	}
	ctx, stop := operationContext(context.Background())
	defer stop()
	return newRuntime(root).run(ctx, args)
}

type usageError struct {
	message string
}

func (e *usageError) Error() string {
	return e.message
}
