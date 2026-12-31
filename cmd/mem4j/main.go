// Command mem4j manages agent instructions and scopes in a Neo4j graph
// and merges the instructions that apply to a set of scopes.
//
//	mem4j scope list
//	mem4j scope create -name <name> -description <text> [-disable-model-invocation]
//	mem4j scope edit -name <name> -description <text>
//	mem4j scope delete -name <name>
//	mem4j instruction recall -scope <name> [-scope <name> ...]
//	mem4j instruction get -key <key> [-file <path|->]
//	mem4j instruction create -key <key> -title <title> -scope <name> [-scope ...] (-body <text> | -file <path|->)
//	mem4j instruction edit -key <key> [-title <title>] [-body <text> | -file <path|->]
//	mem4j instruction link -key <key> -scope <name>
//	mem4j instruction unlink -key <key> -scope <name>
//	mem4j instruction delete -key <key>
//	mem4j reminder recall -scope <name> [-scope ...] (-query <text> | -file <path|->) [-threshold 0.75] [-limit 5]
//	mem4j reminder get -key <key> [-file <path|->]
//	mem4j reminder create [-key <key>] -title <title> -description <text> -scope <name> [-scope ...] (-body <text> | -file <path|->)
//	mem4j reminder edit -key <key> [-title <title>] [-description <text>] [-body <text> | -file <path|->]
//	mem4j reminder link -key <key> -scope <name>
//	mem4j reminder unlink -key <key> -scope <name>
//	mem4j reminder delete -key <key>
//	mem4j graph query (-cypher <text> | -file <path|->)
package main

import (
	"fmt"
	"io"
	"os"
)

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "mem4j:", err)
		os.Exit(1)
	}
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	cmd, err := parseCommand(args, stdin)
	if err != nil {
		return err
	}
	if cmd.helpText != "" {
		_, err := io.WriteString(stdout, cmd.helpText)
		return err
	}
	if cmd.call != nil {
		return cmd.call.run(stdout, stderr)
	}
	return cmd.exec(stdout, stderr)
}
