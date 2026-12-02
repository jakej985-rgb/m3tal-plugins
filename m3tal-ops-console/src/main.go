package main

import (
	"fmt"
	"os"

	opsconsole "github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/cmd/ops-console"
)

func main() {
	if err := opsconsole.Run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "m3tal-ops-console:", err)
		os.Exit(1)
	}
}
